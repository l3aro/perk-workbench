package ternview

import (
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
