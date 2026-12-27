package middleware

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	moziaPolicySnapshotFilename = "policy_snapshot.json"
	moziaSpoolFileSuffix        = ".json.gz"
)

type moziaSpoolFile struct {
	Name       string
	Path       string
	Size       int64
	EventCount int
}

type moziaDiskSpool struct {
	mu  sync.Mutex
	seq atomic.Uint64
}

func newMoziaDiskSpool() *moziaDiskSpool {
	return &moziaDiskSpool{}
}

func parseSpoolEventCount(name string) int {
	base := strings.TrimSuffix(name, moziaSpoolFileSuffix)
	parts := strings.Split(base, "-")
	if len(parts) < 3 {
		return 1
	}
	n, err := strconv.Atoi(parts[len(parts)-1])
	if err != nil || n <= 0 {
		return 1
	}
	return n
}

func (s *moziaDiskSpool) listLocked(dir string) ([]moziaSpoolFile, int64, error) {
	if strings.TrimSpace(dir) == "" {
		return nil, 0, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, 0, nil
		}
		return nil, 0, err
	}
	files := make([]moziaSpoolFile, 0, len(entries))
	var total int64
	staleCutoff := time.Now().Add(-5 * time.Minute)
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if strings.HasSuffix(name, ".tmp") {
			if info, statErr := entry.Info(); statErr == nil && info.ModTime().Before(staleCutoff) {
				_ = os.Remove(filepath.Join(dir, name))
			}
			continue
		}
		if !strings.HasSuffix(name, moziaSpoolFileSuffix) {
			continue
		}
		info, statErr := entry.Info()
		if statErr != nil {
			continue
		}
		files = append(files, moziaSpoolFile{
			Name:       name,
			Path:       filepath.Join(dir, name),
			Size:       info.Size(),
			EventCount: parseSpoolEventCount(name),
		})
		total += info.Size()
	}
	sort.Slice(files, func(i, j int) bool {
		return files[i].Name < files[j].Name
	})
	return files, total, nil
}

// WriteBatch atomically appends a pre-compressed gzip batch to the bounded FIFO spool directory.
// When total spool size exceeds maxBytes, oldest files are evicted FIFO to protect low-spec disks.
func (s *moziaDiskSpool) WriteBatch(dir string, maxBytes int64, gzData []byte, eventCount int) (int64, error) {
	if strings.TrimSpace(dir) == "" || len(gzData) == 0 {
		return 0, fmt.Errorf("invalid spool target")
	}
	if eventCount <= 0 {
		eventCount = 1
	}
	if maxBytes <= 0 {
		maxBytes = 80 * 1024 * 1024
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if err := os.MkdirAll(dir, 0o700); err != nil {
		return 0, err
	}

	seq := s.seq.Add(1)
	finalName := fmt.Sprintf("%020d-%06d-%d%s", time.Now().UnixNano(), seq%1_000_000, eventCount, moziaSpoolFileSuffix)
	tmpPath := filepath.Join(dir, "."+finalName+".tmp")
	finalPath := filepath.Join(dir, finalName)

	if err := writeAtomicFile(tmpPath, finalPath, gzData); err != nil {
		return 0, err
	}

	// Enforce bounded disk budget via FIFO eviction of oldest files (keep at least the newest batch).
	var evictedEvents int64
	files, total, err := s.listLocked(dir)
	if err == nil && total > maxBytes {
		for len(files) > 1 && total > maxBytes {
			oldest := files[0]
			if rmErr := os.Remove(oldest.Path); rmErr == nil {
				total -= oldest.Size
				evictedEvents += int64(oldest.EventCount)
			}
			files = files[1:]
		}
	}
	return evictedEvents, nil
}

// PeekOldest returns the earliest spooled batch file (strict FIFO ordering).
func (s *moziaDiskSpool) PeekOldest(dir string) (*moziaSpoolFile, int, int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	files, total, err := s.listLocked(dir)
	if err != nil || len(files) == 0 {
		return nil, 0, 0, err
	}
	oldest := files[0]
	return &oldest, len(files), total, nil
}

// HasFiles reports whether any pending spooled batch files exist.
func (s *moziaDiskSpool) HasFiles(dir string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	files, _, err := s.listLocked(dir)
	return err == nil && len(files) > 0
}

// Stats returns pending file count and total bytes on disk.
func (s *moziaDiskSpool) Stats(dir string) (int, int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	files, total, err := s.listLocked(dir)
	if err != nil {
		return 0, 0
	}
	return len(files), total
}

// Remove deletes a successfully replayed or poison spool file.
func (s *moziaDiskSpool) Remove(path string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	err := os.Remove(path)
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

func splitSpoolStem(name string) (string, bool) {
	if !strings.HasSuffix(name, moziaSpoolFileSuffix) {
		return "", false
	}
	base := strings.TrimSuffix(name, moziaSpoolFileSuffix)
	lastDash := strings.LastIndexByte(base, '-')
	if lastDash <= 0 {
		return "", false
	}
	return base[:lastDash], true
}

// ReplaceWithSplit replaces a single oversized spool file in-place with two smaller sub-batch files
// using prefix-free binary tree suffixes (.0/.1, .00/.01, ...) so strict FIFO ordering is preserved
// ahead of all subsequent spool files across arbitrary recursive splits.
func (s *moziaDiskSpool) ReplaceWithSplit(dir string, original *moziaSpoolFile, leftGz []byte, leftCount int, rightGz []byte, rightCount int) error {
	if strings.TrimSpace(dir) == "" || original == nil || len(leftGz) == 0 || len(rightGz) == 0 || leftCount <= 0 || rightCount <= 0 {
		return fmt.Errorf("invalid spool split parameters")
	}
	stem, ok := splitSpoolStem(original.Name)
	if !ok {
		return fmt.Errorf("unexpected spool filename: %s", original.Name)
	}
	var leftStem, rightStem string
	if strings.ContainsRune(stem, '.') {
		leftStem = stem + "0"
		rightStem = stem + "1"
	} else {
		leftStem = stem + ".0"
		rightStem = stem + ".1"
	}
	leftName := fmt.Sprintf("%s-%d%s", leftStem, leftCount, moziaSpoolFileSuffix)
	rightName := fmt.Sprintf("%s-%d%s", rightStem, rightCount, moziaSpoolFileSuffix)
	if len(leftName) > 200 || len(rightName) > 200 {
		return fmt.Errorf("spool split depth limit reached")
	}

	leftPath := filepath.Join(dir, leftName)
	rightPath := filepath.Join(dir, rightName)
	leftTmp := filepath.Join(dir, "."+leftName+".tmp")
	rightTmp := filepath.Join(dir, "."+rightName+".tmp")

	s.mu.Lock()
	defer s.mu.Unlock()

	if _, err := os.Stat(original.Path); err != nil {
		return err
	}
	if err := writeAtomicFile(leftTmp, leftPath, leftGz); err != nil {
		return err
	}
	if err := writeAtomicFile(rightTmp, rightPath, rightGz); err != nil {
		_ = os.Remove(leftPath)
		return err
	}
	if err := os.Remove(original.Path); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

func writeAtomicFile(tmpPath, finalPath string, data []byte) error {
	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, finalPath); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

type moziaPolicySnapshotFile struct {
	SavedAt int64              `json:"saved_at"`
	Keys    []MoziaPolicyEntry `json:"keys"`
}

// savePolicySnapshot persists only SHA-256 fingerprints & capture metadata (never raw API keys)
// so gateway cold-starts do not drop telemetry when ERP is momentarily unreachable.
func savePolicySnapshot(dir string, entries []MoziaPolicyEntry) error {
	if strings.TrimSpace(dir) == "" {
		return nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	payload := moziaPolicySnapshotFile{
		SavedAt: time.Now().Unix(),
		Keys:    entries,
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	finalPath := filepath.Join(dir, moziaPolicySnapshotFilename)
	tmpPath := filepath.Join(dir, "."+moziaPolicySnapshotFilename+".tmp")
	return writeAtomicFile(tmpPath, finalPath, raw)
}

func loadPolicySnapshot(dir string) ([]MoziaPolicyEntry, int64, error) {
	if strings.TrimSpace(dir) == "" {
		return nil, 0, nil
	}
	raw, err := os.ReadFile(filepath.Join(dir, moziaPolicySnapshotFilename))
	if err != nil {
		return nil, 0, err
	}
	var payload moziaPolicySnapshotFile
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, 0, err
	}
	return payload.Keys, payload.SavedAt, nil
}

// moziaAlertDeduper dispatches non-blocking, cooldown-deduplicated Feishu webhook notifications.
type moziaAlertDeduper struct {
	mu       sync.Mutex
	lastSent map[string]time.Time
	cooldown time.Duration
	inflight atomic.Bool
	client   *http.Client
}

func newMoziaAlertDeduper(cooldown time.Duration) *moziaAlertDeduper {
	if cooldown <= 0 {
		cooldown = 15 * time.Minute
	}
	return &moziaAlertDeduper{
		lastSent: make(map[string]time.Time),
		cooldown: cooldown,
		client:   &http.Client{Timeout: 5 * time.Second},
	}
}

func (a *moziaAlertDeduper) Notify(webhookURL, key, title, detail string) {
	url := strings.TrimSpace(webhookURL)
	if url == "" || key == "" {
		return
	}
	now := time.Now()
	a.mu.Lock()
	if prev, ok := a.lastSent[key]; ok && now.Sub(prev) < a.cooldown {
		a.mu.Unlock()
		return
	}
	if !a.inflight.CompareAndSwap(false, true) {
		a.mu.Unlock()
		return
	}
	a.lastSent[key] = now
	a.mu.Unlock()

	body, err := json.Marshal(map[string]any{
		"msg_type": "text",
		"content": map[string]string{
			"text": fmt.Sprintf("[TokenPower 遥测告警] %s\n%s\n时间: %s", title, detail, now.Format(time.RFC3339)),
		},
	})
	if err != nil {
		a.inflight.Store(false)
		return
	}

	go func() {
		defer a.inflight.Store(false)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		req, reqErr := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
		if reqErr != nil {
			return
		}
		req.Header.Set("Content-Type", "application/json")
		resp, doErr := a.client.Do(req)
		if doErr != nil {
			return
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1024))
		_ = resp.Body.Close()
	}()
}
