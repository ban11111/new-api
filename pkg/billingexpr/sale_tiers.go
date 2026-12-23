package billingexpr

import (
	"math"
	"regexp"
	"strconv"
	"strings"

	"github.com/expr-lang/expr/ast"
	"github.com/expr-lang/expr/parser"
)

// SaleTier contains only numeric retail rates. Never expose raw conditions,
// request probes or administrator-defined labels in a customer's receipt.
type SaleTier struct {
	MaxInput   int                `json:"max_input,omitempty"`
	AboveInput int                `json:"above_input,omitempty"`
	Label      string             `json:"label"`
	Prices     map[string]float64 `json:"prices"`
}

var publicTierName = regexp.MustCompile(`^(?:[0-9]+k?_(?:[0-9]+k|plus)|[124]K|official|standard|long_context|base|request|image|other|peak|off_peak|short|long|default|normal)$`)

// SaleTiers reads the saved snapshot without evaluating it against today's
// prices or request state. Unsupported formulas don't produce partial rates.
func SaleTiers(expression, matched string) ([]SaleTier, string) {
	_, body := ParseExprVersion(expression)
	body, _, _ = strings.Cut(body, "|||")
	tree, err := parser.Parse(body)
	if err != nil {
		return nil, ""
	}
	var tiers []SaleTier
	selected := ""
	var visit func(ast.Node)
	visit = func(node ast.Node) {
		switch n := node.(type) {
		case *ast.ConditionalNode:
			visit(n.Exp1)
			visit(n.Exp2)
		case *ast.BinaryNode:
			if n.Operator == "*" {
				if isRequestPriceMultiplier(n.Right) {
					visit(n.Left)
				} else if isRequestPriceMultiplier(n.Left) {
					visit(n.Right)
				}
			}
		case *ast.CallNode:
			fn, ok := n.Callee.(*ast.IdentifierNode)
			if !ok || fn.Value != "tier" || len(n.Arguments) != 2 {
				return
			}
			name, ok := n.Arguments[0].(*ast.StringNode)
			if !ok {
				return
			}
			prices := map[string]float64{}
			if !readSaleRates(n.Arguments[1], prices) {
				return
			}
			label := name.Value
			if !publicTierName.MatchString(label) {
				label = "#" + strconv.Itoa(len(tiers)+1)
			}
			if name.Value == matched {
				selected = label
			}
			tiers = append(tiers, SaleTier{Label: label, Prices: prices})
		}
	}
	visit(tree.Node)
	// Only publish a range if the saved condition actually compares total
	// input length. A tier's name alone does not establish its boundary.
	if branch, ok := tree.Node.(*ast.ConditionalNode); ok && len(tiers) == 2 {
		if cond, ok := branch.Cond.(*ast.BinaryNode); ok && cond.Operator == "<=" {
			key, keyOK := cond.Left.(*ast.IdentifierNode)
			limit, limitOK := cond.Right.(*ast.IntegerNode)
			_, first := branch.Exp1.(*ast.CallNode)
			_, second := branch.Exp2.(*ast.CallNode)
			if keyOK && key.Value == "len" && limitOK && limit.Value > 0 && first && second {
				tiers[0].MaxInput = limit.Value
				tiers[1].AboveInput = limit.Value
			}
		}
	}
	return tiers, selected
}

func readSaleRates(node ast.Node, prices map[string]float64) bool {
	if call, ok := node.(*ast.CallNode); ok {
		fn, ok := call.Callee.(*ast.IdentifierNode)
		if !ok || fn.Value != "fixed" || len(call.Arguments) != 1 {
			return false
		}
		price, ok := requestRuleNumber(call.Arguments[0])
		prices["fixed"] = price
		return ok && price >= 0 && !math.IsInf(price, 0)
	}
	n, ok := node.(*ast.BinaryNode)
	if !ok {
		return false
	}
	if n.Operator == "+" {
		return readSaleRates(n.Left, prices) && readSaleRates(n.Right, prices)
	}
	if n.Operator != "*" {
		return false
	}
	key, ok := n.Left.(*ast.IdentifierNode)
	amount := n.Right
	if !ok {
		key, ok = n.Right.(*ast.IdentifierNode)
		amount = n.Left
	}
	if !ok {
		return false
	}
	switch key.Value {
	case "p", "c", "cr", "cc", "cc1h", "cc12h", "img", "img_cr", "img_o", "ai", "ao":
	default:
		return false
	}
	price, ok := requestRuleNumber(amount)
	if !ok || price < 0 || math.IsInf(price, 0) {
		return false
	}
	prices[key.Value] += price
	return true
}
