package sql

import (
	"fmt"
	"strings"
	"unicode"
)

// SplitStatements splits a SQL script into individual executable statements.
// Semicolons inside single/double-quoted strings, backtick/bracket identifiers,
// line or block comments, and PostgreSQL dollar-quoted bodies never split.
// Comment-only segments and blank input are ignored. An unterminated string,
// block comment, or dollar-quoted body is an error naming the construct.
func SplitStatements(input string) ([]string, error) {
	input = strings.TrimPrefix(input, "\ufeff")
	var (
		statements []string
		current    strings.Builder
		seenCode   bool
		state      = scriptNormal
		commentDep int
		dollarTag  string
		dollarTail []rune
		quoteRune  rune
	)
	flush := func() {
		if !seenCode {
			current.Reset()
			return
		}
		text := strings.TrimSpace(current.String())
		current.Reset()
		seenCode = false
		if text != "" {
			statements = append(statements, text)
		}
	}
	runes := []rune(input)
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		switch state {
		case scriptNormal:
			switch {
			case r == '-' && i+1 < len(runes) && runes[i+1] == '-':
				current.WriteRune(r)
				current.WriteRune(runes[i+1])
				i++
				state = scriptLineComment
			case r == '#':
				current.WriteRune(r)
				state = scriptHashComment
			case r == '/' && i+1 < len(runes) && runes[i+1] == '*':
				current.WriteRune(r)
				current.WriteRune(runes[i+1])
				i++
				state = scriptBlockComment
				commentDep = 1
			case r == '\'' || r == '"' || r == '`':
				seenCode = true
				quoteRune = r
				state = scriptQuote
				current.WriteRune(r)
			case r == '[':
				seenCode = true
				quoteRune = ']'
				state = scriptBracket
				current.WriteRune(r)
			case r == '$':
				if tag, ok := dollarQuoteTag(runes, i); ok {
					seenCode = true
					dollarTag = tag
					dollarTail = dollarTail[:0]
					state = scriptDollar
					current.WriteString(tag)
					i += len(tag) - 1
				} else {
					seenCode = true
					current.WriteRune(r)
				}
			case r == ';':
				current.WriteRune(r)
				flush()
			default:
				if !unicode.IsSpace(r) {
					seenCode = true
				}
				current.WriteRune(r)
			}
		case scriptLineComment, scriptHashComment:
			current.WriteRune(r)
			if r == '\n' {
				state = scriptNormal
			}
		case scriptBlockComment:
			current.WriteRune(r)
			if r == '*' && i+1 < len(runes) && runes[i+1] == '/' {
				current.WriteRune(runes[i+1])
				i++
				commentDep--
				if commentDep == 0 {
					state = scriptNormal
				}
			} else if r == '/' && i+1 < len(runes) && runes[i+1] == '*' {
				current.WriteRune(runes[i+1])
				i++
				commentDep++
			}
		case scriptQuote:
			seenCode = true
			current.WriteRune(r)
			if r == '\\' && i+1 < len(runes) {
				i++
				current.WriteRune(runes[i])
				continue
			}
			if r == quoteRune {
				if i+1 < len(runes) && runes[i+1] == quoteRune {
					i++
					current.WriteRune(runes[i])
					continue
				}
				state = scriptNormal
			}
		case scriptBracket:
			seenCode = true
			current.WriteRune(r)
			if r == quoteRune {
				if i+1 < len(runes) && runes[i+1] == quoteRune {
					i++
					current.WriteRune(runes[i])
					continue
				}
				state = scriptNormal
			}
		case scriptDollar:
			seenCode = true
			current.WriteRune(r)
			dollarTail = append(dollarTail, r)
			tagRunes := []rune(dollarTag)
			if len(dollarTail) > len(tagRunes) {
				dollarTail = dollarTail[len(dollarTail)-len(tagRunes):]
			}
			if len(dollarTail) == len(tagRunes) && string(dollarTail) == dollarTag {
				state = scriptNormal
			}
		}
	}
	switch state {
	case scriptNormal, scriptLineComment, scriptHashComment:
		if seenCode {
			flush()
		}
	case scriptQuote:
		return nil, fmt.Errorf("unterminated quoted value")
	case scriptBracket:
		return nil, fmt.Errorf("unterminated bracketed identifier")
	case scriptBlockComment:
		return nil, fmt.Errorf("unterminated block comment")
	case scriptDollar:
		return nil, fmt.Errorf("unterminated dollar-quoted body %s", dollarTag)
	}
	return statements, nil
}

type scriptState uint8

const (
	scriptNormal scriptState = iota
	scriptLineComment
	scriptHashComment
	scriptBlockComment
	scriptQuote
	scriptBracket
	scriptDollar
)

// dollarQuoteTag recognizes a PostgreSQL dollar-quote opener at start: $tag$
// where tag is empty or an identifier.
func dollarQuoteTag(runes []rune, start int) (string, bool) {
	if start >= len(runes) || runes[start] != '$' {
		return "", false
	}
	i := start + 1
	for i < len(runes) {
		r := runes[i]
		if r == '$' {
			return string(runes[start : i+1]), true
		}
		if i == start+1 {
			if !(r == '_' || unicode.IsLetter(r)) {
				return "", false
			}
		} else if !(r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r)) {
			return "", false
		}
		i++
	}
	return "", false
}
