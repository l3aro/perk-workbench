// Package explain analyzes canonical driver explain plans for presentation:
// it assigns visual categories, computes self-cost shares, flattens the tree
// for navigation, and formats numeric plan facts. It is pure and shared by
// the TUI and the Tern native surface so both render the same plan truth.
package explain

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"

	sharedsql "github.com/l3aro/perk-workbench/internal/sql"
)

// HeatLevel classifies a node's share of total cost.
type HeatLevel string

const (
	HeatNone HeatLevel = "none"
	HeatCool HeatLevel = "cool"
	HeatWarm HeatLevel = "warm"
	HeatHot  HeatLevel = "hot"
)

// Node is one normalized plan node.
type Node struct {
	ID         string
	NodeType   string
	Title      string
	Category   sharedsql.ExplainCategory
	Relation   string
	Index      string
	Cost       *float64
	CostModel  string
	Rows       *float64
	ActualRows *float64
	Width      *float64
	Details    []string

	Depth    int
	Parent   int   // index in Model.Nodes, -1 for a root
	Children []int // indices into Model.Nodes, pre-order

	SelfCost    *float64
	CostShare   *float64
	Heat        HeatLevel
	RowMismatch *float64 // actual/estimate when at least 2x off, nil otherwise
}

// Model is a plan prepared for rendering and navigation.
type Model struct {
	Plan    sharedsql.ExplainPlan
	Nodes   []Node // pre-order flattened tree
	Roots   []int
	HasCost bool
}

// ModeLabel gives a stable human label for the explain mode IDs used by the
// built-in drivers. Unknown plugin-defined mode IDs display as-is.
func ModeLabel(mode string) string {
	switch mode {
	case "plan", "bytecode":
		return "EXPLAIN"
	case "analyze":
		return "EXPLAIN ANALYZE"
	case "query-plan":
		return "EXPLAIN QUERY PLAN"
	case "queryPlanner":
		return "Explain query planner"
	case "executionStats":
		return "Explain execution stats"
	default:
		return mode
	}
}

// Build normalizes a driver plan into a navigable model.
func Build(plan sharedsql.ExplainPlan) Model {
	model := Model{Plan: plan}
	var appendNode func(raw sharedsql.ExplainNode, depth, parent int) int
	appendNode = func(raw sharedsql.ExplainNode, depth, parent int) int {
		index := len(model.Nodes)
		category := normalizeCategory(raw.Category)
		if category == "" {
			category = Categorize(raw.NodeType)
		}
		node := Node{
			ID:         raw.ID,
			NodeType:   raw.NodeType,
			Title:      raw.Title,
			Category:   category,
			Relation:   raw.Relation,
			Index:      raw.Index,
			Cost:       raw.Cost,
			CostModel:  raw.CostModel,
			Rows:       raw.Rows,
			ActualRows: raw.ActualRows,
			Width:      raw.Width,
			Details:    append([]string(nil), raw.Details...),
			Depth:      depth,
			Parent:     parent,
			Heat:       HeatNone,
		}
		if node.ID == "" {
			node.ID = strconv.Itoa(index + 1)
		}
		if node.NodeType == "" {
			node.NodeType = node.Title
		}
		if node.Title == "" {
			node.Title = node.NodeType
		}
		model.Nodes = append(model.Nodes, node)
		if parent < 0 {
			model.Roots = append(model.Roots, index)
		} else {
			model.Nodes[parent].Children = append(model.Nodes[parent].Children, index)
		}
		for _, child := range raw.Children {
			appendNode(child, depth+1, index)
		}
		return index
	}
	for _, root := range plan.Nodes {
		appendNode(root, 0, -1)
	}
	model.computeCosts()
	model.computeMismatches()
	return model
}

// totalCost is the subtree cost used to subtract from a cumulative parent.
func (m *Model) totalCost(index int) (float64, bool) {
	node := &m.Nodes[index]
	if node.CostModel == sharedsql.ExplainCostUnknown {
		return 0, false
	}
	if node.CostModel == sharedsql.ExplainCostSelf {
		total := 0.0
		if node.Cost != nil {
			total = *node.Cost
		}
		for _, child := range node.Children {
			if value, ok := m.totalCost(child); ok {
				total += value
			}
		}
		return total, true
	}
	if node.Cost == nil {
		return 0, false
	}
	return *node.Cost, true
}

func (m *Model) computeCosts() {
	totalSelf := 0.0
	for index := range m.Nodes {
		node := &m.Nodes[index]
		if node.Cost == nil || node.CostModel == sharedsql.ExplainCostUnknown {
			continue
		}
		var self *float64
		switch node.CostModel {
		case sharedsql.ExplainCostSelf:
			value := math.Max(0, *node.Cost)
			self = &value
		default:
			value := math.Max(0, *node.Cost)
			for _, child := range node.Children {
				if childTotal, ok := m.totalCost(child); ok {
					value -= childTotal
				}
			}
			value = math.Max(0, value)
			self = &value
		}
		node.SelfCost = self
		totalSelf += *self
	}
	if totalSelf <= 0 {
		return
	}
	m.HasCost = true
	for index := range m.Nodes {
		node := &m.Nodes[index]
		if node.SelfCost == nil {
			continue
		}
		share := *node.SelfCost / totalSelf
		node.CostShare = &share
		node.Heat = HeatLevelFor(share)
	}
}

func (m *Model) computeMismatches() {
	for index := range m.Nodes {
		node := &m.Nodes[index]
		if node.ActualRows == nil || node.Rows == nil || *node.Rows == 0 {
			continue
		}
		ratio := *node.ActualRows / *node.Rows
		if ratio >= 2 || ratio <= 0.5 {
			node.RowMismatch = &ratio
		}
	}
}

// HeatLevelFor maps a cost share onto the shared heat thresholds.
func HeatLevelFor(share float64) HeatLevel {
	switch {
	case share > 0.2:
		return HeatHot
	case share >= 0.05:
		return HeatWarm
	default:
		return HeatCool
	}
}

func normalizeCategory(category sharedsql.ExplainCategory) sharedsql.ExplainCategory {
	switch category {
	case sharedsql.ExplainCategoryResult,
		sharedsql.ExplainCategorySort,
		sharedsql.ExplainCategoryJoin,
		sharedsql.ExplainCategoryTableScan,
		sharedsql.ExplainCategoryIndexScan,
		sharedsql.ExplainCategoryLookup,
		sharedsql.ExplainCategoryMaterialize,
		sharedsql.ExplainCategoryAggregate,
		sharedsql.ExplainCategoryExchange,
		sharedsql.ExplainCategoryModify,
		sharedsql.ExplainCategoryOther:
		return category
	default:
		return ""
	}
}

// categoryRules is order-sensitive: "Merge Join" is a join while a bare
// "Merge" is materialization; "Clustered Index Scan" is a table scan while
// "Index Scan" is not; "SORT AGGREGATE" is an aggregate.
var categoryRules = []struct {
	pattern  *regexp.Regexp
	category sharedsql.ExplainCategory
}{
	{regexp.MustCompile(`(?i)^(?:merge join|merge semi join|merge anti join)$`), sharedsql.ExplainCategoryJoin},
	{regexp.MustCompile(`(?i)(?:hash join|hash semi join|hash anti join|merge join|nested loops?|nest loop|hash2|cartesian|nested loop inner join|nested loop left join|nested loop semi join)`), sharedsql.ExplainCategoryJoin},
	{regexp.MustCompile(`(?i)(?:aggregate|group by|grouping_operation|hashaggregate|groupaggregate|group|hagr\d*|sagr\d*)`), sharedsql.ExplainCategoryAggregate},
	{regexp.MustCompile(`(?i)^sort\b|\b-?sort\b|ordering_operation|sortgroup|hashgroup|use temp b-tree for (?:order|group)`), sharedsql.ExplainCategorySort},
	{regexp.MustCompile(`(?i)(?:gather|parallelism|px send|px receive|px block|exchange|repartition|distribute)`), sharedsql.ExplainCategoryExchange},
	{regexp.MustCompile(`(?i)^(?:insert|update|delete|replace)\b|^merge$|modifytable|table (?:insert|update|delete|merge)|clustered index (?:insert|update|delete|merge)|load table|\bdml\b|^transaction\b|^(?:insert|update|delete|replace)`), sharedsql.ExplainCategoryModify},
	{regexp.MustCompile(`(?i)^(?:index\s+)?.{0,20}(?:lookup|fetch)\b|key\s+lookup|rowid\s+lookup|table access by .*rowid|idhack|^eq_ref$|^const$|^system$`), sharedsql.ExplainCategoryLookup},
	{regexp.MustCompile(`(?i)clustered index scan|seq scan|sequential scan|table scan|table access (?:storage )?full|cscn\d*|collscan|^scan\b|^all$`), sharedsql.ExplainCategoryTableScan},
	{regexp.MustCompile(`(?i)index.*(?:scan|seek|only scan)|bitmap index scan|bitmap heap scan|ssek\d*|csek\d*|bmsk\d*|^search\b|ixscan|ixseek|^ref$|^range$|^index$|^index_merge$|^ref_or_null$|^fulltext$`), sharedsql.ExplainCategoryIndexScan},
	{regexp.MustCompile(`(?i)materiali[sz]|spool|\bhash\b|\bcte\b|temp table transformation|worktable|memoize|co-routine|^materialize\b`), sharedsql.ExplainCategoryMaterialize},
	{regexp.MustCompile(`(?i)result|^select\b|select statement|limit|query_block|nset\d*|prjt\d*|union|\btop\b|compound query|subquery|values scan|append|^unique$|windowagg|projectset|setop`), sharedsql.ExplainCategoryResult},
}

// Categorize derives the visual category from an operator label. Adapters
// that know their engine's categories can set ExplainNode.Category instead.
func Categorize(nodeType string) sharedsql.ExplainCategory {
	normalized := strings.TrimSpace(nodeType)
	if normalized == "" {
		return sharedsql.ExplainCategoryOther
	}
	for _, rule := range categoryRules {
		if rule.pattern.MatchString(normalized) {
			return rule.category
		}
	}
	return sharedsql.ExplainCategoryOther
}

// CategoryLabel returns a short human label for a category.
func CategoryLabel(category sharedsql.ExplainCategory) string {
	switch category {
	case sharedsql.ExplainCategoryResult:
		return "Result"
	case sharedsql.ExplainCategorySort:
		return "Sort"
	case sharedsql.ExplainCategoryJoin:
		return "Join"
	case sharedsql.ExplainCategoryTableScan:
		return "Table scan"
	case sharedsql.ExplainCategoryIndexScan:
		return "Index scan"
	case sharedsql.ExplainCategoryLookup:
		return "Lookup"
	case sharedsql.ExplainCategoryMaterialize:
		return "Materialize"
	case sharedsql.ExplainCategoryAggregate:
		return "Aggregate"
	case sharedsql.ExplainCategoryExchange:
		return "Exchange"
	case sharedsql.ExplainCategoryModify:
		return "Modify"
	default:
		return "Other"
	}
}

// CategoryGlyph is a compact single-column marker for terminal layouts.
func CategoryGlyph(category sharedsql.ExplainCategory) string {
	switch category {
	case sharedsql.ExplainCategoryResult:
		return "▣"
	case sharedsql.ExplainCategorySort:
		return "↕"
	case sharedsql.ExplainCategoryJoin:
		return "⋈"
	case sharedsql.ExplainCategoryTableScan:
		return "▤"
	case sharedsql.ExplainCategoryIndexScan:
		return "◈"
	case sharedsql.ExplainCategoryLookup:
		return "⌕"
	case sharedsql.ExplainCategoryMaterialize:
		return "▧"
	case sharedsql.ExplainCategoryAggregate:
		return "Σ"
	case sharedsql.ExplainCategoryExchange:
		return "⇄"
	case sharedsql.ExplainCategoryModify:
		return "✎"
	default:
		return "◇"
	}
}

// FormatNumber renders a plan number with K/M/B suffixes, or an em dash when
// unknown.
func FormatNumber(value *float64) string {
	if value == nil || math.IsNaN(*value) || math.IsInf(*value, 0) {
		return "—"
	}
	return FormatFloat(*value)
}

// FormatFloat formats a known plan number.
func FormatFloat(value float64) string {
	abs := math.Abs(value)
	switch {
	case abs >= 1e9:
		return trimZero(value/1e9) + "B"
	case abs >= 1e6:
		return trimZero(value/1e6) + "M"
	case abs >= 1e3:
		return trimZero(value/1e3) + "K"
	default:
		return trimZero(value)
	}
}

func trimZero(value float64) string {
	if value == math.Trunc(value) {
		return strconv.FormatFloat(value, 'f', 0, 64)
	}
	return strconv.FormatFloat(value, 'f', 1, 64)
}

// FormatCostShare formats a cost share as a percentage.
func FormatCostShare(share *float64) string {
	if share == nil {
		return "—"
	}
	return fmt.Sprintf("%.1f%%", *share*100)
}

// FormatMismatch renders the measured/estimated row ratio when flagged.
func FormatMismatch(ratio *float64) string {
	if ratio == nil {
		return ""
	}
	return fmt.Sprintf("×%.1f", *ratio)
}

// NodeTitle returns the heading for a node.
func NodeTitle(node Node) string {
	if strings.TrimSpace(node.Title) != "" {
		return node.Title
	}
	if strings.TrimSpace(node.NodeType) != "" {
		return node.NodeType
	}
	return "Plan node"
}

// SummaryRow is one flat row of the summary table.
type SummaryRow struct {
	NodeIndex  int
	Depth      int
	Operator   string
	Relation   string
	IndexName  string
	CostShare  string
	Rows       string
	ActualRows string
	Mismatch   string
	Details    []string
}

// SummaryRows returns the flat summary in pre-order.
func (m Model) SummaryRows() []SummaryRow {
	rows := make([]SummaryRow, len(m.Nodes))
	for index, node := range m.Nodes {
		rows[index] = SummaryRow{
			NodeIndex:  index,
			Depth:      node.Depth,
			Operator:   NodeTitle(node),
			Relation:   node.Relation,
			IndexName:  node.Index,
			CostShare:  FormatCostShare(node.CostShare),
			Rows:       FormatNumber(node.Rows),
			ActualRows: FormatNumber(node.ActualRows),
			Mismatch:   FormatMismatch(node.RowMismatch),
			Details:    node.Details,
		}
	}
	return rows
}
