package lineage

import (
	"sort"
	"strings"
	"unicode"

	sharedsql "github.com/l3aro/perk-workbench/internal/sql"
)

type Reference struct {
	Object  sharedsql.SchemaObject
	Columns []string // target columns mentioned by the definition; "*" included when SQL wildcard found
	Via     []string // upstream object names on the path from the target; empty for direct references
}

type Report struct {
	Target     string
	Column     string
	References []Reference
	Lines      []string
}

const maxDepth = 5

type tokenKind uint8

const (
	tokenIdent tokenKind = iota
	tokenDot
	tokenStar
	tokenComma
	tokenOther
)

type token struct {
	kind tokenKind
	text string
}

type definitionInfo struct {
	identifiers map[string]struct{}
	pairs       map[string]struct{}
	wildcard    bool
}

type nameMatcher struct {
	bare      string
	qualified string
}

type candidate struct {
	object    sharedsql.SchemaObject
	info      definitionInfo
	name      nameMatcher
	key       string
	canonical string
}

type node struct {
	key       string
	matcher   nameMatcher
	via       []string
	depth     int
	isTarget  bool
	canonical string
}

type referenceRecord struct {
	object sharedsql.SchemaObject
	info   definitionInfo
	via    []string
}

// Analyze reports definitions that depend on targetTable, directly or through
// up to maxDepth levels of intermediate definitions.
func Analyze(objects []sharedsql.SchemaObject, targetTable string, targetColumns []string, targetColumn string) Report {
	report := Report{Target: targetTable, Column: targetColumn}
	targetMatcher := newNameMatcher(targetTable)
	targetParts := parseQualifiedName(targetTable)
	targetCanonical := strings.Join(targetParts, ".")
	if targetMatcher.bare == "" {
		report.Lines = []string{emptyLine(targetTable, targetColumn)}
		return report
	}

	candidates := make([]candidate, 0, len(objects))
	for _, object := range objects {
		if !isDefinitionObject(object.Type) || strings.TrimSpace(object.Definition) == "" {
			continue
		}
		key, canonical := objectIdentity(object)
		candidates = append(candidates, candidate{
			object:    object,
			info:      extractDefinition(object.Definition),
			name:      newNameMatcher(object.Name),
			key:       key,
			canonical: canonical,
		})
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		leftType := strings.ToLower(candidates[i].object.Type)
		rightType := strings.ToLower(candidates[j].object.Type)
		if leftType != rightType {
			return leftType < rightType
		}
		leftName := strings.ToLower(candidates[i].object.Name)
		rightName := strings.ToLower(candidates[j].object.Name)
		if leftName != rightName {
			return leftName < rightName
		}
		return candidates[i].object.Name < candidates[j].object.Name
	})

	targetKey := "target\x00" + targetCanonical
	queue := []node{{
		key:       targetKey,
		matcher:   targetMatcher,
		depth:     0,
		isTarget:  true,
		canonical: targetCanonical,
	}}
	reached := map[string]struct{}{targetKey: {}}
	var records []referenceRecord

	for head := 0; head < len(queue); head++ {
		current := queue[head]
		if current.depth >= maxDepth {
			continue
		}
		for index := range candidates {
			item := &candidates[index]
			if _, ok := reached[item.key]; ok {
				continue
			}
			if current.isTarget && item.canonical != "" && item.canonical == targetCanonical {
				continue
			}
			if !current.matcher.matches(item.info) {
				continue
			}
			records = append(records, referenceRecord{
				object: item.object,
				info:   item.info,
				via:    cloneStrings(current.via),
			})
			path := append(cloneStrings(current.via), item.object.Name)
			reached[item.key] = struct{}{}
			queue = append(queue, node{
				key:       item.key,
				matcher:   item.name,
				via:       path,
				depth:     current.depth + 1,
				canonical: item.canonical,
			})
		}
	}

	columnFilter := normalizedIdentifier(targetColumn)
	references := make([]Reference, 0, len(records))
	for _, record := range records {
		if targetColumn != "" && !record.info.wildcard {
			if _, ok := record.info.identifiers[columnFilter]; !ok {
				continue
			}
		}
		references = append(references, Reference{
			Object:  record.object,
			Columns: mentionedColumns(record.info, targetColumns),
			Via:     record.via,
		})
	}
	sort.SliceStable(references, func(i, j int) bool {
		leftType := strings.ToLower(references[i].Object.Type)
		rightType := strings.ToLower(references[j].Object.Type)
		if leftType != rightType {
			return leftType < rightType
		}
		leftName := strings.ToLower(references[i].Object.Name)
		rightName := strings.ToLower(references[j].Object.Name)
		if leftName != rightName {
			return leftName < rightName
		}
		return references[i].Object.Name < references[j].Object.Name
	})
	report.References = references

	if len(references) == 0 {
		report.Lines = []string{emptyLine(targetTable, targetColumn)}
		return report
	}
	report.Lines = make([]string, 0, len(references))
	for _, reference := range references {
		report.Lines = append(report.Lines, referenceLine(reference))
	}
	return report
}

func isDefinitionObject(objectType string) bool {
	switch strings.ToLower(strings.TrimSpace(objectType)) {
	case "view", "trigger", "routine", "function", "procedure":
		return true
	default:
		return false
	}
}

func objectIdentity(object sharedsql.SchemaObject) (key, canonical string) {
	canonical = strings.Join(parseQualifiedName(object.Name), ".")
	if canonical == "" {
		canonical = strings.ToLower(strings.TrimSpace(object.Name))
	}
	key = strings.ToLower(strings.TrimSpace(object.Type)) + "\x00" + canonical
	return key, canonical
}

func extractDefinition(definition string) definitionInfo {
	tokens := scanSQL(definition)
	info := definitionInfo{
		identifiers: make(map[string]struct{}),
		pairs:       make(map[string]struct{}),
	}
	for index, current := range tokens {
		if current.kind == tokenStar {
			if wildcardStar(tokens, index) {
				info.wildcard = true
			}
			continue
		}
		if current.kind != tokenIdent {
			continue
		}
		info.identifiers[current.text] = struct{}{}
		var chain strings.Builder
		chain.WriteString(current.text)
		for next := index; next+2 < len(tokens) && tokens[next+1].kind == tokenDot && tokens[next+2].kind == tokenIdent; {
			chain.WriteString(".")
			chain.WriteString(tokens[next+2].text)
			info.pairs[chain.String()] = struct{}{}
			next += 2
		}
	}
	return info
}

func wildcardStar(tokens []token, index int) bool {
	if index == 0 {
		return false
	}
	previous := tokens[index-1]
	switch previous.kind {
	case tokenDot, tokenComma:
		return true
	case tokenIdent:
		switch previous.text {
		case "select", "distinct", "all":
			return true
		}
	}
	return false
}

func scanSQL(input string) []token {
	runes := []rune(input)
	tokens := make([]token, 0, len(runes)/4)
	for index := 0; index < len(runes); {
		current := runes[index]
		switch {
		case unicode.IsSpace(current):
			index++
		case current == '-' && index+1 < len(runes) && runes[index+1] == '-':
			index += 2
			for index < len(runes) && runes[index] != '\n' {
				index++
			}
		case current == '#':
			index++
			for index < len(runes) && runes[index] != '\n' {
				index++
			}
		case current == '/' && index+1 < len(runes) && runes[index+1] == '*':
			index += 2
			depth := 1
			for index < len(runes) && depth > 0 {
				switch {
				case runes[index] == '/' && index+1 < len(runes) && runes[index+1] == '*':
					depth++
					index += 2
				case runes[index] == '*' && index+1 < len(runes) && runes[index+1] == '/':
					depth--
					index += 2
				default:
					index++
				}
			}
		case current == '\'':
			index = skipSingleQuoted(runes, index)
		case current == '"' || current == '`' || current == '[':
			text, next := readQuotedIdentifier(runes, index)
			if text != "" {
				tokens = append(tokens, token{kind: tokenIdent, text: strings.ToLower(text)})
			}
			index = next
		case current == '.':
			tokens = append(tokens, token{kind: tokenDot})
			index++
		case current == '*':
			tokens = append(tokens, token{kind: tokenStar})
			index++
		case current == ',':
			tokens = append(tokens, token{kind: tokenComma})
			index++
		case current == '$':
			if next, ok := skipDollarTag(runes, index); ok {
				index = next
			} else {
				tokens = append(tokens, token{kind: tokenOther})
				index++
			}
		case unicode.IsDigit(current):
			index = skipNumber(runes, index)
			tokens = append(tokens, token{kind: tokenOther})
		case isIdentifierStart(current):
			start := index
			index++
			for index < len(runes) && isIdentifierContinue(runes[index]) {
				index++
			}
			tokens = append(tokens, token{kind: tokenIdent, text: strings.ToLower(string(runes[start:index]))})
		default:
			tokens = append(tokens, token{kind: tokenOther})
			index++
		}
	}
	return tokens
}

func skipDollarTag(runes []rune, start int) (int, bool) {
	index := start + 1
	for index < len(runes) && (unicode.IsLetter(runes[index]) || unicode.IsDigit(runes[index]) || runes[index] == '_') {
		index++
	}
	if index < len(runes) && runes[index] == '$' {
		return index + 1, true
	}
	return start, false
}

func skipSingleQuoted(runes []rune, start int) int {
	index := start + 1
	for index < len(runes) {
		if runes[index] == '\\' {
			index += 2
			continue
		}
		if runes[index] == '\'' {
			if index+1 < len(runes) && runes[index+1] == '\'' {
				index += 2
				continue
			}
			return index + 1
		}
		index++
	}
	return len(runes)
}

func readQuotedIdentifier(runes []rune, start int) (string, int) {
	closing := runes[start]
	if closing == '[' {
		closing = ']'
	}
	var text strings.Builder
	index := start + 1
	for index < len(runes) {
		if runes[index] == closing {
			if index+1 < len(runes) && runes[index+1] == closing {
				text.WriteRune(closing)
				index += 2
				continue
			}
			return text.String(), index + 1
		}
		text.WriteRune(runes[index])
		index++
	}
	return text.String(), len(runes)
}

func skipNumber(runes []rune, start int) int {
	index := start
	for index < len(runes) {
		current := runes[index]
		switch {
		case unicode.IsDigit(current) || unicode.IsLetter(current) || current == '_':
			index++
		case current == '.' && index+1 < len(runes) && unicode.IsDigit(runes[index+1]):
			index++
		case (current == '+' || current == '-') && index > start && (runes[index-1] == 'e' || runes[index-1] == 'E'):
			index++
		default:
			return index
		}
	}
	return index
}

func isIdentifierStart(r rune) bool {
	return unicode.IsLetter(r) || r == '_'
}

func isIdentifierContinue(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '$'
}

func parseQualifiedName(raw string) []string {
	runes := []rune(raw)
	var parts []string
	var current strings.Builder
	closing := rune(0)
	appendPart := func() {
		text := strings.ToLower(strings.TrimSpace(current.String()))
		current.Reset()
		if text != "" {
			parts = append(parts, text)
		}
	}
	for index := 0; index < len(runes); {
		value := runes[index]
		if closing != 0 {
			if value == closing {
				if index+1 < len(runes) && runes[index+1] == closing {
					current.WriteRune(value)
					index += 2
					continue
				}
				closing = 0
				index++
				continue
			}
			current.WriteRune(value)
			index++
			continue
		}
		switch value {
		case '"', '`':
			closing = value
			index++
		case '[':
			closing = ']'
			index++
		case '.':
			appendPart()
			index++
		default:
			current.WriteRune(value)
			index++
		}
	}
	appendPart()
	return parts
}

func newNameMatcher(raw string) nameMatcher {
	parts := parseQualifiedName(raw)
	if len(parts) == 0 {
		return nameMatcher{}
	}
	return nameMatcher{
		bare:      parts[len(parts)-1],
		qualified: strings.Join(parts, "."),
	}
}

func (matcher nameMatcher) matches(info definitionInfo) bool {
	if matcher.bare == "" {
		return false
	}
	if _, ok := info.identifiers[matcher.bare]; ok {
		return true
	}
	if matcher.qualified != "" {
		if _, ok := info.pairs[matcher.qualified]; ok {
			return true
		}
	}
	return false
}

func normalizedIdentifier(raw string) string {
	parts := parseQualifiedName(raw)
	if len(parts) == 0 {
		return strings.ToLower(strings.TrimSpace(raw))
	}
	return parts[len(parts)-1]
}

func mentionedColumns(info definitionInfo, targetColumns []string) []string {
	var columns []string
	seen := make(map[string]struct{}, len(targetColumns)+1)
	for _, column := range targetColumns {
		normalized := normalizedIdentifier(column)
		if normalized == "" {
			continue
		}
		if _, ok := info.identifiers[normalized]; !ok {
			continue
		}
		if _, ok := seen[normalized]; ok {
			continue
		}
		seen[normalized] = struct{}{}
		columns = append(columns, column)
	}
	if info.wildcard {
		if _, ok := seen["*"]; !ok {
			columns = append(columns, "*")
		}
	}
	return columns
}

func referenceLine(reference Reference) string {
	line := reference.Object.Type + " " + reference.Object.Name
	if len(reference.Via) > 0 {
		line += " ← via " + strings.Join(reference.Via, " → ")
		return line
	}
	if len(reference.Columns) > 0 {
		line += " ← columns: " + strings.Join(reference.Columns, ", ")
	}
	return line
}

func emptyLine(targetTable, targetColumn string) string {
	target := targetTable
	if targetColumn != "" {
		target += "." + targetColumn
	}
	return "No definitions reference " + target + "."
}

func cloneStrings(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	result := make([]string, len(values))
	copy(result, values)
	return result
}
