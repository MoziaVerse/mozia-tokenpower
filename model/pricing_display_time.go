package model

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/expr-lang/expr"
	"github.com/expr-lang/expr/ast"
	"github.com/expr-lang/expr/vm"
)

// Only sums of token * constant (or constant * token) terms have an unambiguous per-token price.
func collectPricingTokenRates(node ast.Node, rates map[string]float64) bool {
	binary, ok := node.(*ast.BinaryNode)
	if !ok {
		return false
	}
	if binary.Operator == "+" {
		return collectPricingTokenRates(binary.Left, rates) && collectPricingTokenRates(binary.Right, rates)
	}
	if binary.Operator != "*" {
		return false
	}
	if variable, ok := binary.Left.(*ast.IdentifierNode); ok {
		if price, valid := pricingNumber(binary.Right); valid {
			rates[variable.Value] += price
			return true
		}
	}
	if variable, ok := binary.Right.(*ast.IdentifierNode); ok {
		if price, valid := pricingNumber(binary.Left); valid {
			rates[variable.Value] += price
			return true
		}
	}
	return false
}

func pricingNumber(node ast.Node) (float64, bool) {
	switch number := node.(type) {
	case *ast.IntegerNode:
		return float64(number.Value), number.Value >= 0
	case *ast.FloatNode:
		return number.Value, number.Value >= 0 && !math.IsNaN(number.Value) && !math.IsInf(number.Value, 0)
	default:
		return 0, false
	}
}

func pricingTimeSchedule(condition ast.Node) string {
	zone := ""
	// hour/weekday predicates have exactly 168 states; other time or
	// request functions retain dynamic display until their schedules are supported.
	unsupported := ast.Find(condition, func(node ast.Node) bool {
		switch n := node.(type) {
		case *ast.BinaryNode:
			switch n.Operator {
			case "&&", "and", "||", "or", "<", "<=", ">", ">=", "==", "!=":
				return false
			default:
				return true
			}
		case *ast.UnaryNode:
			return n.Operator != "!" && n.Operator != "not"
		case *ast.CallNode:
			if len(n.Arguments) != 1 {
				return true
			}
			name := n.Callee.String()
			if name != "hour" && name != "weekday" {
				return true
			}
			tz, ok := n.Arguments[0].(*ast.StringNode)
			if !ok || tz.Value == "" || (zone != "" && zone != tz.Value) {
				return true
			}
			zone = tz.Value
		case *ast.IdentifierNode:
			return n.Value != "hour" && n.Value != "weekday"
		case *ast.IntegerNode, *ast.FloatNode, *ast.StringNode, *ast.BoolNode:
		default:
			return true
		}
		return false
	})
	if unsupported != nil || zone == "" {
		return ""
	}
	if _, err := time.LoadLocation(zone); err != nil {
		return ""
	}
	day, hour := 0, 0
	env := map[string]any{
		"weekday": func(string) int { return day },
		"hour":    func(string) int { return hour },
	}
	program, err := expr.Compile(condition.String(), expr.Env(env), expr.AsBool())
	if err != nil {
		return ""
	}
	weekdays := []string{"周日", "周一", "周二", "周三", "周四", "周五", "周六"}
	daysByHours := make(map[string][]string)
	var schedules []string
	for d := 1; d <= 7; d++ {
		day = d % 7
		start := -1
		var intervals []string
		for hour = 0; hour <= 24; hour++ {
			active := false
			if hour < 24 {
				result, err := vm.Run(program, env)
				if err != nil {
					return ""
				}
				active = result.(bool)
			}
			if active && start < 0 {
				start = hour
			} else if !active && start >= 0 {
				intervals = append(intervals, fmt.Sprintf("%02d:00–%02d:00", start, hour))
				start = -1
			}
		}
		if len(intervals) == 0 {
			continue
		}
		hours := strings.Join(intervals, "、")
		if _, exists := daysByHours[hours]; !exists {
			schedules = append(schedules, hours)
		}
		daysByHours[hours] = append(daysByHours[hours], weekdays[day])
	}
	for i, hours := range schedules {
		schedules[i] = strings.Join(daysByHours[hours], "、") + " " + hours
	}
	if len(schedules) == 0 {
		return ""
	}
	if zone == "Asia/Shanghai" {
		zone = "北京时间"
	}
	return strings.Join(schedules, "；") + "（" + zone + "）"
}
