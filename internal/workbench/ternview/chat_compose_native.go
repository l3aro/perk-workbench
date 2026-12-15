package ternview

import (
	"context"
	"strconv"
	"strings"

	"github.com/stencil-hq/tern-sdk/go/tern"
	"github.com/stencil-hq/tern-sdk/go/tern/ui"
)

// renderChatMarkdown renders the assistant's Markdown as native text spans:
// fenced code stays monospace, headings and bold read strong, inline code
// and inline bold are styled, and blank lines survive as spacing.
func renderChatMarkdown(content string) tern.Nodes {
	var nodes tern.Nodes
	fenced := false
	for _, line := range strings.Split(content, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") {
			fenced = !fenced
			continue
		}
		if fenced {
			nodes = append(nodes, ui.Text{Spans: []ui.Span{{T: line, S: "code"}}})
			continue
		}
		switch {
		case trimmed == "":
			nodes = append(nodes, ui.Text{Text: ""})
		case strings.HasPrefix(trimmed, "#"):
			text := strings.TrimSpace(strings.TrimLeft(trimmed, "#"))
			nodes = append(nodes, ui.Text{Spans: []ui.Span{{T: text, S: "strong"}}})
		case strings.HasPrefix(trimmed, "- "), strings.HasPrefix(trimmed, "* "):
			nodes = append(nodes, ui.Text{Spans: append([]ui.Span{{T: "• "}}, markdownSpans(trimmed[2:])...)})
		case strings.HasPrefix(trimmed, "> "):
			nodes = append(nodes, ui.Text{Spans: []ui.Span{{T: trimmed[2:], S: "muted"}}})
		default:
			nodes = append(nodes, ui.Text{Spans: markdownSpans(line)})
		}
	}
	return nodes
}

// markdownSpans styles inline code and bold runs; unmatched markers are
// kept literally.
func markdownSpans(text string) []ui.Span {
	var spans []ui.Span
	add := func(value, style string) {
		if value == "" {
			return
		}
		if style == "" && len(spans) > 0 && spans[len(spans)-1].S == "" {
			spans[len(spans)-1].T += value
			return
		}
		spans = append(spans, ui.Span{T: value, S: style})
	}
	for len(text) > 0 {
		if strings.HasPrefix(text, "`") {
			if end := strings.Index(text[1:], "`"); end >= 0 {
				add(text[1:1+end], "code")
				text = text[2+end:]
				continue
			}
		}
		if strings.HasPrefix(text, "**") {
			if end := strings.Index(text[2:], "**"); end >= 0 {
				add(text[2:2+end], "strong")
				text = text[4+end:]
				continue
			}
		}
		next := len(text)
		if index := strings.IndexAny(text, "`*"); index > 0 {
			next = index
		}
		add(text[:next], "")
		text = text[next:]
	}
	return spans
}

// chatConfigState is the native AI setup form: one provider and the
// assistant model persisted to the user AI configuration.
type chatConfigState struct {
	fields []schemaField
	values []string
	focus  int
	cursor int
	err    string
}

var chatConfigFields = []schemaField{
	{"id", "Provider ID", "openai"},
	{"name", "Provider name", "OpenAI"},
	{"api", "API (openai, anthropic, gemini, openai-compatible)", "openai"},
	{"base_url", "Base URL", "https://api.openai.com/v1"},
	{"api_key", "API key (env:NAME or literal)", "env:OPENAI_API_KEY"},
	{"models", "Models (comma separated)", "gpt-4o-mini"},
	{"model", "Assistant model", "gpt-4o-mini"},
}

func (v *viewer) openChatConfig() bool {
	values := []string{"openai", "OpenAI", "openai", "https://api.openai.com/v1", "env:OPENAI_API_KEY", "gpt-4o-mini", "gpt-4o-mini"}
	if v.configDraft != nil {
		values = append([]string(nil), v.configDraft...)
	}
	v.chatConfig = &chatConfigState{fields: chatConfigFields, values: values}
	return true
}

func (v *viewer) closeChatConfig() {
	v.chatConfig = nil
}

func (v *viewer) saveChatConfig(ctx context.Context) bool {
	form := v.chatConfig
	if form == nil || v.snapshot.ChatRequest == nil {
		return false
	}
	value := func(index int) string {
		if index < 0 || index >= len(form.values) {
			return ""
		}
		return strings.TrimSpace(form.values[index])
	}
	config := AIProviderConfig{
		ID: value(0), Name: value(1), API: value(2), BaseURL: value(3), APIKey: value(4),
		Models: value(5), Model: value(6),
	}
	if config.ID == "" || config.API == "" || config.BaseURL == "" || config.Models == "" {
		form.err = "provider ID, API, base URL and at least one model are required"
		return false
	}
	if config.Name == "" {
		config.Name = config.ID
	}
	if config.Model == "" {
		config.Model = strings.TrimSpace(strings.Split(config.Models, ",")[0])
	}
	v.configDraft = append([]string(nil), form.values...)
	v.chatConfig = nil
	v.snapshot.ChatRequest(ctx, ChatRequest{Action: "configure-ai", AI: &config, ConversationID: v.snapshot.Chat.ActiveID, RunID: v.snapshot.Chat.RunID})
	v.message = "Saving AI configuration…"
	return true
}

func (v *viewer) chatConfigOverlay() tern.Element {
	form := v.chatConfig
	body := tern.Nodes{}
	for i, field := range form.fields {
		cursor := len([]rune(form.values[i]))
		body = append(body, ui.Text{Spans: []ui.Span{{T: field.label, S: "muted"}}}, ui.Input{
			Common: ui.Common{Key: "field-" + strconv.Itoa(i), Aria: field.label},
			Field:  ui.Field{Text: form.values[i], Cursor: &cursor, Placeholder: ui.T(field.placeholder), Variant: ui.InputField, Mode: "insert"},
		})
	}
	if form.err != "" {
		body = append(body, ui.Text{Spans: []ui.Span{{T: form.err, S: "error"}}})
	}
	return ui.Overlay{
		Common: ui.Common{Key: "chat-config"},
		Modal:  true,
		Size:   ui.SizeSM,
		Icon:   ui.IconBrain,
		Head:   ui.T("AI setup"),
		Meta:   ui.T("User AI configuration"),
		Foot: ui.Row{Common: ui.Common{Key: "foot"}, Gap: ui.GapSM, Justify: ui.JustifyEnd, Children: tern.Nodes{
			ui.Button{Common: ui.Common{Key: "cancel"}, Text: "Cancel", Variant: ui.ButtonQuiet, Keys: []string{"escape"}},
			ui.Button{Common: ui.Common{Key: "save"}, Text: "Save", Variant: ui.ButtonPrimary, Keys: []string{"ctrl", "enter"}},
		}},
		Children: body,
	}
}

func (v *viewer) chatConfigInput(ctx context.Context, input tern.Input) bool {
	form := v.chatConfig
	if form == nil {
		return false
	}
	switch e := input.(type) {
	case tern.Key:
		switch {
		case e.Is("escape"):
			v.closeChatConfig()
			return true
		case e.Is("ctrl+enter"), e.Is("ctrl+s"):
			v.saveChatConfig(ctx)
			return true
		case e.Is("tab"), e.Is("shift+tab"):
			delta := 1
			if e.Is("shift+tab") {
				delta = -1
			}
			form.focus = (form.focus + delta + len(form.fields)) % len(form.fields)
			form.cursor = len([]rune(form.values[form.focus]))
			return true
		case e.Is("up"):
			form.focus = (form.focus - 1 + len(form.fields)) % len(form.fields)
			form.cursor = len([]rune(form.values[form.focus]))
			return true
		case e.Is("down"):
			form.focus = (form.focus + 1) % len(form.fields)
			form.cursor = len([]rune(form.values[form.focus]))
			return true
		case e.Is("enter"):
			v.saveChatConfig(ctx)
			return true
		}
		value := []rune(form.values[form.focus])
		cursor := min(max(form.cursor, 0), len(value))
		switch {
		case e.Text != "" && !e.Ctrl && !e.Alt && !e.Meta:
			insert := []rune(e.Text)
			value = append(append(append([]rune(nil), value[:cursor]...), insert...), value[cursor:]...)
			cursor += len(insert)
		case e.Is("backspace") && cursor > 0:
			value = append(value[:cursor-1], value[cursor:]...)
			cursor--
		case e.Is("delete") && cursor < len(value):
			value = append(value[:cursor], value[cursor+1:]...)
		case e.Is("left"):
			cursor--
		case e.Is("right"):
			cursor++
		case e.Is("home"):
			cursor = 0
		case e.Is("end"):
			cursor = len(value)
		default:
			return false
		}
		form.values[form.focus], form.cursor, form.err = string(value), max(0, min(len(value), cursor)), ""
		return true
	case *tern.Focus:
		if index, ok := strings.CutPrefix(e.ID, "layer.chat-config.field-"); ok {
			if i, err := strconv.Atoi(index); err == nil && i >= 0 && i < len(form.fields) {
				form.focus, form.cursor = i, len([]rune(form.values[i]))
				return true
			}
		}
	case *tern.Action:
		switch e.ID {
		case "layer.chat-config.foot.save":
			v.saveChatConfig(ctx)
			return true
		case "layer.chat-config.foot.cancel":
			v.closeChatConfig()
			return true
		}
	}
	return false
}
