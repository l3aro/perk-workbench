// Based on github.com/l3aro/perk-workbench-plugin-sdk-go/driver v0.1.1.
package driver

import (
	"fmt"
	"strings"
	"unicode"
)

type ErrorKind string

const (
	KindValidation     ErrorKind = "validation"
	KindAuthentication ErrorKind = "authentication"
	KindConnection     ErrorKind = "connection"
	KindOperation      ErrorKind = "operation"
	KindUnsupported    ErrorKind = "unsupported"
	KindCancelled      ErrorKind = "cancelled"
	KindProtocol       ErrorKind = "protocol"
	KindPluginCrash    ErrorKind = "plugin_crash"
)

type OperationError struct {
	Code               int
	Kind               ErrorKind
	Plugin             string
	Method             string
	Hint               string
	SuggestedStatement string
	Message            string
}

func (e *OperationError) Error() string { return e.Message }
func NewOperationError(kind ErrorKind, message string) *OperationError {
	if !validErrorKind(kind) {
		kind = KindOperation
	}
	return &OperationError{Code: -32000, Kind: kind, Message: message}
}
func (e *OperationError) WithCode(code int) *OperationError { e.Code = code; return e }
func (e *OperationError) WithAdvisory(hint, statement string) *OperationError {
	e.Hint, e.SuggestedStatement = hint, statement
	return e
}
func (e *OperationError) WithProvenance(plugin, method string) *OperationError {
	e.Plugin, e.Method = plugin, method
	return e
}
func validErrorKind(kind ErrorKind) bool {
	switch kind {
	case KindValidation, KindAuthentication, KindConnection, KindOperation, KindUnsupported, KindCancelled, KindProtocol, KindPluginCrash:
		return true
	default:
		return false
	}
}
func Normalize(err error) *OperationError {
	if err == nil {
		return nil
	}
	if value, ok := err.(*OperationError); ok {
		if !validErrorKind(value.Kind) {
			value.Kind = KindOperation
		}
		if value.Code == 0 {
			value.Code = -32000
		}
		return value
	}
	return &OperationError{Code: -32603, Kind: KindOperation, Message: err.Error()}
}

func ValidateCapabilities(c Capabilities) error {
	if strings.TrimSpace(c.Name) == "" {
		return fmt.Errorf("capabilities.name must not be blank")
	}
	if strings.TrimSpace(c.Display) == "" {
		return fmt.Errorf("capabilities.display must not be blank")
	}
	if c.QueryLanguage != nil {
		q := c.QueryLanguage
		if strings.TrimSpace(q.Name) == "" || strings.TrimSpace(q.EditorLabel) == "" || strings.TrimSpace(q.Placeholder) == "" {
			return fmt.Errorf("query_language name, editor_label, and placeholder are required")
		}
		if len(q.Commands) > MaxQueryCommands {
			return fmt.Errorf("query_language.commands exceeds %d entries", MaxQueryCommands)
		}
		seen := map[string]bool{}
		for i, command := range q.Commands {
			if strings.TrimSpace(command.Name) == "" || len([]rune(command.Name)) > MaxQueryCommandNameRunes {
				return fmt.Errorf("query_language.commands[%d].name is blank or too long", i)
			}
			for _, r := range command.Name {
				if !((r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_') {
					return fmt.Errorf("query_language.commands[%d].name has invalid characters", i)
				}
			}
			if strings.TrimSpace(command.Usage) == "" || len([]rune(command.Usage)) > MaxQueryCommandUsageRunes || hasControl(command.Usage) {
				return fmt.Errorf("query_language.commands[%d].usage is invalid", i)
			}
			if strings.TrimSpace(command.Summary) == "" || len([]rune(command.Summary)) > MaxQueryCommandSummaryRunes || hasControl(command.Summary) {
				return fmt.Errorf("query_language.commands[%d].summary is invalid", i)
			}
			key := strings.ToLower(command.Name)
			if seen[key] {
				return fmt.Errorf("query_language command %q is repeated", command.Name)
			}
			seen[key] = true
		}
	}
	if c.Workspace != nil {
		w := c.Workspace
		seenTabs := map[StandardWorkspaceTab]bool{}
		for _, tab := range w.StandardTabs {
			switch tab {
			case StandardWorkspaceTabColumns, StandardWorkspaceTabIndexes, StandardWorkspaceTabForeignKeys, StandardWorkspaceTabDiagram:
			default:
				return fmt.Errorf("workspace standard tab %q is invalid", tab)
			}
			if seenTabs[tab] {
				return fmt.Errorf("workspace standard tab %q is repeated", tab)
			}
			seenTabs[tab] = true
		}
		if len(w.CustomViews) > MaxCustomWorkspaceViews {
			return fmt.Errorf("workspace custom_views exceeds %d entries", MaxCustomWorkspaceViews)
		}
		ids, labels := map[string]bool{}, map[string]bool{}
		for i, view := range w.CustomViews {
			if strings.TrimSpace(view.ID) == "" || len([]rune(view.ID)) > MaxWorkspaceViewIDRunes || hasControl(view.ID) {
				return fmt.Errorf("workspace custom view %d id is invalid", i)
			}
			if strings.TrimSpace(view.Label) == "" || len([]rune(view.Label)) > MaxWorkspaceViewLabelRunes || hasControl(view.Label) {
				return fmt.Errorf("workspace custom view %d label is invalid", i)
			}
			id, label := strings.ToLower(view.ID), strings.ToLower(view.Label)
			if ids[id] {
				return fmt.Errorf("workspace custom view id %q is repeated", view.ID)
			}
			if labels[label] {
				return fmt.Errorf("workspace custom view label %q is repeated", view.Label)
			}
			ids[id], labels[label] = true, true
			if len(view.Scopes) == 0 {
				return fmt.Errorf("workspace custom view %q needs a scope", view.ID)
			}
			seen := map[WorkspaceViewScope]bool{}
			for _, scope := range view.Scopes {
				switch scope {
				case WorkspaceViewDatabase, WorkspaceViewSchema, WorkspaceViewTable:
				default:
					return fmt.Errorf("workspace custom view %q has invalid scope", view.ID)
				}
				if seen[scope] {
					return fmt.Errorf("workspace custom view %q repeats scope", view.ID)
				}
				seen[scope] = true
			}
		}
	}
	if c.Explain != nil {
		if len(c.Explain.Modes) > 16 {
			return fmt.Errorf("explain.modes exceeds 16 entries")
		}
		seen := map[string]bool{}
		for i, mode := range c.Explain.Modes {
			if strings.TrimSpace(mode.ID) == "" || len([]rune(mode.ID)) > 64 || hasControl(mode.ID) {
				return fmt.Errorf("explain.modes[%d].id is invalid", i)
			}
			if strings.TrimSpace(mode.Label) == "" || len([]rune(mode.Label)) > 64 || hasControl(mode.Label) {
				return fmt.Errorf("explain.modes[%d].label is invalid", i)
			}
			if seen[mode.ID] {
				return fmt.Errorf("explain mode %q is repeated", mode.ID)
			}
			seen[mode.ID] = true
		}
	}
	return nil
}
func hasControl(value string) bool {
	for _, r := range value {
		if unicode.IsControl(r) {
			return true
		}
	}
	return false
}
