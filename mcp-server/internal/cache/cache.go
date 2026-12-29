package cache

import (
	"encoding/json"
	"strings"
	"sync"
	"time"
)

const maxCacheEntries = 512

type entry struct {
	data      []byte
	expiresAt time.Time
}

// Store is a bounded, caller-isolated TTL cache storing JSON snapshots so
// callers never share mutable Go references or cross-tenant data.
type Store struct {
	mu      sync.RWMutex
	ttl     time.Duration
	entries map[string]entry
	now     func() time.Time
}

func New(ttl time.Duration) *Store {
	return &Store{
		ttl:     ttl,
		entries: make(map[string]entry),
		now:     time.Now,
	}
}

func (s *Store) Enabled() bool {
	return s != nil && s.ttl > 0
}

func cacheKey(callerRef, key string) string {
	return callerRef + "|" + key
}

func (s *Store) Get(callerRef, key string, out any) bool {
	if !s.Enabled() || callerRef == "" {
		return false
	}
	fullKey := cacheKey(callerRef, key)
	s.mu.RLock()
	item, ok := s.entries[fullKey]
	s.mu.RUnlock()
	if !ok || s.now().After(item.expiresAt) {
		return false
	}
	return json.Unmarshal(item.data, out) == nil
}

func (s *Store) Set(callerRef, key string, value any) {
	if !s.Enabled() || callerRef == "" {
		return
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return
	}
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.entries) >= maxCacheEntries {
		for k, v := range s.entries {
			if now.After(v.expiresAt) {
				delete(s.entries, k)
			}
		}
		if len(s.entries) >= maxCacheEntries {
			clear(s.entries)
		}
	}
	s.entries[cacheKey(callerRef, key)] = entry{
		data:      encoded,
		expiresAt: now.Add(s.ttl),
	}
}

// InvalidateDomain drops every cached entry whose domain key starts with prefix
// across all callers after a write operation succeeds.
func (s *Store) InvalidateDomain(prefix string) {
	if !s.Enabled() {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for k := range s.entries {
		_, domainKey, ok := strings.Cut(k, "|")
		if ok && strings.HasPrefix(domainKey, prefix) {
			delete(s.entries, k)
		}
	}
}
