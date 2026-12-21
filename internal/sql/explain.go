package sql

import (
	"context"
	"fmt"
	"math"
	"strings"
)

// Explain limits bound one adapter's plan so the workbench can render and
// navigate every tree without unbounded work or recursion.
const (
	MaxExplainNodes      = 1000
	MaxExplainDepth      = 64
	MaxExplainModes      = 16
	MaxExplainModeRunes  = 64
	MaxExplainLabelRunes = 64
)

// ExplainCategory is the closed visual category of one plan node. Adapters
// may set it explicitly; an empty category lets the host derive one from
// NodeType using its shared operator heuristics. Unknown values render as
// ExplainCategoryOther.
type ExplainCategory string

const (
	ExplainCategoryResult      ExplainCategory = "result"
	ExplainCategorySort        ExplainCategory = "sort"
	ExplainCategoryJoin        ExplainCategory = "join"
	ExplainCategoryTableScan   ExplainCategory = "tscan"
	ExplainCategoryIndexScan   ExplainCategory = "iscan"
	ExplainCategoryLookup      ExplainCategory = "lookup"
	ExplainCategoryMaterialize ExplainCategory = "mat"
	ExplainCategoryAggregate   ExplainCategory = "agg"
	ExplainCategoryExchange    ExplainCategory = "xchg"
	ExplainCategoryModify      ExplainCategory = "mod"
	ExplainCategoryOther       ExplainCategory = "other"
)

// Explain cost attribution models. The zero value is cumulative: Cost is
// the subtree total and the host subtracts child costs to attribute a node's
// own share. Adapters that already report a local cost use
// ExplainCostSelf; adapters whose numbers cannot be compared use
// ExplainCostUnknown.
const (
	ExplainCostCumulative = ""
	ExplainCostSelf       = "self"
	ExplainCostUnknown    = "unknown"
)

// ExplainMode advertises one way a driver can produce a plan. ID is stable
// within one connection and travels in ExplainRequest.Mode; Label is the
// human-facing picker text (for example "EXPLAIN ANALYZE"). Analyze marks a
// mode that executes the statement to collect measured data, so the host can
// refuse it on a read-only connection.
type ExplainMode struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
	Analyze     bool   `json:"analyze,omitempty"`
}

// ExplainCapability is the optional explanation capability a plugin or
// driver advertises. A non-nil capability means the service implements
// ExplainProvider. Modes is an optional static summary; the session's
// ExplainOptions call remains authoritative per statement and version.
type ExplainCapability struct {
	Modes []ExplainMode `json:"modes,omitempty"`
}

// ExplainRequest asks for one plan. Statement is the user's original
// statement without any EXPLAIN prefix; Mode is an ID returned by
// ExplainOptions (empty selects the driver's default).
type ExplainRequest struct {
	Statement string `json:"statement"`
	Mode      string `json:"mode,omitempty"`
}

// ExplainNode is one canonical plan node. Adapters translate their engine's
// native plan into this shape and keep engine-specific details in Details.
type ExplainNode struct {
	// ID is optional and stable within its plan; the host synthesizes one
	// when empty.
	ID string `json:"id,omitempty"`
	// NodeType is the operator label, for example "Seq Scan" or "Hash Join".
	NodeType string `json:"node_type"`
	// Title overrides the rendered heading when the adapter has a richer
	// label; NodeType remains the machine-facing operator name.
	Title string `json:"title,omitempty"`
	// Category is an optional visual hint; empty lets the host classify
	// NodeType with its shared heuristics.
	Category ExplainCategory `json:"category,omitempty"`
	// Relation and Index name the object the node reads, when known.
	Relation string `json:"relation,omitempty"`
	Index    string `json:"index,omitempty"`
	// Cost follows CostModel. Rows is estimated rows; ActualRows is measured
	// rows (per execution/loop when the engine reports it); Width is row
	// width when reported.
	Cost       *float64 `json:"cost,omitempty"`
	CostModel  string   `json:"cost_model,omitempty"`
	Rows       *float64 `json:"rows,omitempty"`
	ActualRows *float64 `json:"actual_rows,omitempty"`
	Width      *float64 `json:"width,omitempty"`
	// Details carries engine-specific lines for the selected-node panel.
	Details  []string      `json:"details,omitempty"`
	Children []ExplainNode `json:"children,omitempty"`
}

// ExplainPlan is one parsed plan plus the raw artifact and the native
// explain statement used to obtain it.
type ExplainPlan struct {
	// Statement is the backend-native explain statement/command that
	// produced the plan, used for history and replay. Empty when the
	// adapter has no single replayable statement.
	Statement string `json:"statement,omitempty"`
	// Mode echoes the selected mode ID.
	Mode string `json:"mode,omitempty"`
	// Nodes are the plan roots (usually one).
	Nodes []ExplainNode `json:"nodes"`
	// Raw is the engine's raw plan text/JSON/XML shown in the Raw view;
	// RawFormat names it ("json", "text", "xml").
	Raw       string   `json:"raw,omitempty"`
	RawFormat string   `json:"raw_format,omitempty"`
	Warnings  []string `json:"warnings,omitempty"`
}

// ExplainProvider is the optional service interface implemented by drivers
// that support visual query plans. ExplainOptions reports the modes valid
// for one statement on this connection; Explain executes the chosen mode.
// Both methods are pure with respect to the mode/statement pair, except that
// an Analyze mode may execute the statement.
type ExplainProvider interface {
	ExplainOptions(context.Context, string) []ExplainMode
	Explain(context.Context, ExplainRequest) (ExplainPlan, error)
}

// ValidateExplainCapability checks the optional capability shape. Nil and a
// zero capability are valid; advertised modes must be bounded and uniquely
// identified.
func ValidateExplainCapability(capability *ExplainCapability) error {
	if capability == nil {
		return nil
	}
	if len(capability.Modes) > MaxExplainModes {
		return fmt.Errorf("explain modes exceed %d entries", MaxExplainModes)
	}
	seen := map[string]bool{}
	for _, mode := range capability.Modes {
		if err := validateExplainMode(mode); err != nil {
			return err
		}
		if seen[mode.ID] {
			return fmt.Errorf("explain mode %q is repeated", mode.ID)
		}
		seen[mode.ID] = true
	}
	return nil
}

func validateExplainMode(mode ExplainMode) error {
	if strings.TrimSpace(mode.ID) == "" || len([]rune(mode.ID)) > MaxExplainModeRunes || hasControlText(mode.ID) {
		return fmt.Errorf("explain mode id must be nonblank, control-free, and at most %d characters", MaxExplainModeRunes)
	}
	if strings.TrimSpace(mode.Label) == "" || len([]rune(mode.Label)) > MaxExplainLabelRunes || hasControlText(mode.Label) {
		return fmt.Errorf("explain mode label must be nonblank, control-free, and at most %d characters", MaxExplainLabelRunes)
	}
	return nil
}

// ValidateExplainModes checks one ExplainOptions reply. Empty is valid (the
// statement is not explainable); non-empty entries must be unique and bounded.
func ValidateExplainModes(modes []ExplainMode) error {
	if len(modes) > MaxExplainModes {
		return fmt.Errorf("explain modes exceed %d entries", MaxExplainModes)
	}
	seen := map[string]bool{}
	for _, mode := range modes {
		if err := validateExplainMode(mode); err != nil {
			return err
		}
		if seen[mode.ID] {
			return fmt.Errorf("explain mode %q is repeated", mode.ID)
		}
		seen[mode.ID] = true
	}
	return nil
}

// ValidateExplainPlan bounds a plan crossing the plugin or driver boundary.
// Empty plans are valid; adapters may return one with a warning.
func ValidateExplainPlan(plan ExplainPlan) error {
	seen := 0
	var visit func(nodes []ExplainNode, depth int) error
	visit = func(nodes []ExplainNode, depth int) error {
		if depth > MaxExplainDepth {
			return fmt.Errorf("explain plan exceeds depth %d", MaxExplainDepth)
		}
		for _, node := range nodes {
			seen++
			if seen > MaxExplainNodes {
				return fmt.Errorf("explain plan exceeds %d nodes", MaxExplainNodes)
			}
			if !validExplainNumber(node.Cost) || !validExplainNumber(node.Rows) || !validExplainNumber(node.ActualRows) || !validExplainNumber(node.Width) {
				return fmt.Errorf("explain node %q has an invalid numeric value", node.NodeType)
			}
			if err := visit(node.Children, depth+1); err != nil {
				return err
			}
		}
		return nil
	}
	return visit(plan.Nodes, 0)
}

func validExplainNumber(value *float64) bool {
	if value == nil {
		return true
	}
	return !math.IsNaN(*value) && !math.IsInf(*value, 0) && *value >= 0
}

func hasControlText(value string) bool {
	for _, r := range value {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

// StatementKeyword returns the leading SQL keyword, skipping whitespace and
// leading line/block comments, uppercased. It is a lightweight classifier for
// driver capability checks, not a parser.
func StatementKeyword(statement string) string {
	for {
		statement = strings.TrimSpace(statement)
		switch {
		case strings.HasPrefix(statement, "--"):
			if index := strings.IndexByte(statement, '\n'); index >= 0 {
				statement = statement[index+1:]
				continue
			}
			return ""
		case strings.HasPrefix(statement, "/*"):
			if index := strings.Index(statement[2:], "*/"); index >= 0 {
				statement = statement[index+4:]
				continue
			}
			return ""
		}
		break
	}
	for index, runeValue := range statement {
		if !((runeValue >= 'a' && runeValue <= 'z') || (runeValue >= 'A' && runeValue <= 'Z')) {
			return strings.ToUpper(statement[:index])
		}
	}
	return strings.ToUpper(statement)
}
