package app

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/l3aro/perk-workbench/internal/datamove"
	sharedsql "github.com/l3aro/perk-workbench/internal/sql"
	"github.com/l3aro/perk-workbench/internal/workbench/uikit"
	tea "github.com/l3aro/perk-workbench/third_party/bubbletea"
	"github.com/l3aro/perk-workbench/third_party/huh"
)

type transferMode uint8

const (
	transferExport transferMode = iota
	transferImport
)

// dataTransferForm is the modal export/import form. Export writes the
// current result set to CSV/TSV/JSON; import inserts rows (or documents)
// from a file into the selected table/collection.
type dataTransferForm struct {
	mode    transferMode
	form    *huh.Form
	path    string
	format  string
	target  string
	source  string
	confirm *confirmationDialog

	exportColumns []string
	exportRows    [][]*string
}

type exportPending struct {
	path    string
	format  datamove.Format
	columns []string
	rows    [][]*string
}

// transferDoneMsg completes one asynchronous export or import.
type transferDoneMsg struct {
	mode      transferMode
	path      string
	format    datamove.Format
	target    string
	rows      int
	startedAt time.Time
	err       error
}

func (m *Model) openExportForm() tea.Cmd {
	columns, rows, source, ok := m.currentExportResult()
	if !ok || len(columns) == 0 {
		m.setStatus("no result set to export")
		return nil
	}
	width := max(min(m.layout.tableViewportWidth, 72), 40)
	transfer := &dataTransferForm{
		mode:          transferExport,
		format:        string(datamove.FormatCSV),
		source:        source,
		exportColumns: columns,
		exportRows:    rows,
	}
	transfer.form = newForm(huh.NewGroup(
		huh.NewSelect[string]().Key("format").Title("Format").Options(
			huh.NewOption("CSV", string(datamove.FormatCSV)),
			huh.NewOption("TSV", string(datamove.FormatTSV)),
			huh.NewOption("JSON", string(datamove.FormatJSON)),
		).Value(&transfer.format),
		uikit.NewEditableInput(huh.NewInput().Key("path").Title("File path").Placeholder("export.csv").Value(&transfer.path), &transfer.path),
	)).WithShowHelp(width >= 40).WithWidth(width)
	m.overlay.dataTransfer = transfer
	return transfer.form.Init()
}

func (m *Model) openImportForm() tea.Cmd {
	if m.ReadOnly {
		m.setStatus("connection is read-only")
		return nil
	}
	if m.SelectedTable == "" || m.browse.component.ObjectListMode() {
		m.setStatus("open a table to import data into")
		return nil
	}
	capabilities := m.writeCapabilities()
	if !capabilities.RowWriter && capabilities.Document == nil {
		m.setStatus(safeText(m.rowWriteUnsupportedError().Error()))
		return nil
	}
	width := max(min(m.layout.tableViewportWidth, 72), 40)
	transfer := &dataTransferForm{
		mode:   transferImport,
		format: string(datamove.FormatCSV),
		target: m.SelectedTable,
	}
	fields := []huh.Field{
		uikit.NewEditableInput(huh.NewInput().Key("path").Title("File path").Placeholder("import.csv").Value(&transfer.path), &transfer.path),
		huh.NewSelect[string]().Key("format").Title("Format").Options(
			huh.NewOption("CSV", string(datamove.FormatCSV)),
			huh.NewOption("TSV", string(datamove.FormatTSV)),
			huh.NewOption("JSON", string(datamove.FormatJSON)),
		).Value(&transfer.format),
	}
	if capabilities.RowWriter {
		fields = append(fields, uikit.NewEditableInput(huh.NewInput().Key("target").Title("Table").Value(&transfer.target), &transfer.target))
	}
	transfer.form = newForm(huh.NewGroup(fields...)).WithShowHelp(width >= 40).WithWidth(width)
	m.overlay.dataTransfer = transfer
	return transfer.form.Init()
}

// copyCurrentResultSet copies the whole loaded result set to the clipboard as
// TSV, which pastes directly into spreadsheet applications.
func (m *Model) copyCurrentResultSet() tea.Cmd {
	columns, rows, _, ok := m.currentExportResult()
	if !ok || len(columns) == 0 {
		m.setStatus("no result set to copy")
		return nil
	}
	data, err := datamove.Encode(datamove.FormatTSV, columns, rows)
	if err != nil {
		m.setStatus(safeText("copy result set: " + err.Error()))
		return nil
	}
	m.setStatus(fmt.Sprintf("copied %d rows to clipboard (TSV)", len(rows)))
	return copyQueryLogStatement(string(data))
}

// currentExportResult resolves the visible result set for the active
// workspace tab. The tab query keeps raw rows separately from the table; the
// browse and custom views carry sharedsql.Result directly.
func (m Model) currentExportResult() (columns []string, rows [][]*string, source string, ok bool) {
	if m.State != stateReady || m.Focus != focusWorkspace {
		return nil, nil, "", false
	}
	switch m.Tab {
	case tabQuery:
		columns, rows, ok := m.queryResultForExport()
		if !ok {
			return nil, nil, "", false
		}
		return columns, rows, "query result", true
	case tabBrowse:
		if m.browse.component.ObjectListMode() {
			return nil, nil, "", false
		}
		result := m.browse.component.Result
		if len(result.Columns) == 0 {
			return nil, nil, "", false
		}
		return result.Columns, resultExportRows(result), "browse result", true
	case tabCustom:
		result := m.workspace.result
		if len(result.Columns) == 0 {
			return nil, nil, "", false
		}
		return result.Columns, resultExportRows(result), "workspace view", true
	}
	return nil, nil, "", false
}

// queryResultForExport resolves the current query result independent of the
// workspace focus, so native surfaces can export the result they display.
func (m Model) queryResultForExport() (columns []string, rows [][]*string, ok bool) {
	tableColumns := m.queryLog.results.Columns()
	if len(tableColumns) == 0 || m.queryLog.resultsColumnCount == 0 {
		return nil, nil, false
	}
	columns = make([]string, len(tableColumns))
	for i, column := range tableColumns {
		columns[i] = column.Title
	}
	displayRows := m.queryLog.results.Rows()
	rows = make([][]*string, len(displayRows))
	for rowIndex, displayRow := range displayRows {
		row := make([]*string, len(displayRow))
		for cellIndex, cell := range displayRow {
			if rowIndex < len(m.queryLog.resultsRaw) && cellIndex < len(m.queryLog.resultsRaw[rowIndex]) {
				row[cellIndex] = m.queryLog.resultsRaw[rowIndex][cellIndex]
				continue
			}
			value := cell
			row[cellIndex] = &value
		}
		rows[rowIndex] = row
	}
	return columns, rows, true
}

func resultExportRows(result sharedsql.Result) [][]*string {
	if len(result.UntruncatedRows) == len(result.Rows) {
		return result.UntruncatedRows
	}
	return result.Rows
}

// updateDataTransfer routes one message while the export/import overlay is
// open: the overwrite confirmation first, then Escape and the huh form.
func (m Model) updateDataTransfer(message tea.Msg) (tea.Model, tea.Cmd) {
	transfer := m.overlay.dataTransfer
	if transfer == nil {
		return m, nil
	}
	if transfer.confirm != nil {
		completed, action := transfer.confirm.Update(message, m.layout.width, m.layout.height)
		if !completed {
			return m, nil
		}
		transfer.confirm = nil
		if action != "overwrite" {
			m.overlay.dataTransfer = nil
			return m, nil
		}
		pending := exportPending{
			path:    transfer.path,
			format:  transfer.selectedFormat(),
			columns: transfer.exportColumns,
			rows:    transfer.exportRows,
		}
		m.overlay.dataTransfer = nil
		return m, m.executeExport(pending)
	}
	if keyPress, ok := message.(tea.KeyPressMsg); ok && keyPress.Key().Code == tea.KeyEscape {
		m.overlay.dataTransfer = nil
		return m, nil
	}
	model, command := transfer.form.Update(message)
	transfer.form = model.(*huh.Form)
	if transfer.form.State != huh.StateCompleted {
		return m, command
	}
	switch transfer.mode {
	case transferExport:
		return m.submitExportTransfer(transfer)
	case transferImport:
		return m.submitImportTransfer(transfer)
	}
	return m, command
}

func (t *dataTransferForm) selectedFormat() datamove.Format {
	format, err := datamove.ParseFormat(t.format)
	if err != nil {
		return datamove.FormatCSV
	}
	return format
}

func (m Model) submitExportTransfer(transfer *dataTransferForm) (tea.Model, tea.Cmd) {
	format, err := datamove.ParseFormat(transfer.format)
	if err != nil {
		m.overlay.dataTransfer = nil
		m.setStatus(safeText(err.Error()))
		return m, nil
	}
	path, err := datamove.ExpandPath(transfer.path)
	if err != nil {
		m.overlay.dataTransfer = nil
		m.setStatus(safeText("export failed: " + err.Error()))
		return m, nil
	}
	transfer.path = path
	if info, statErr := os.Stat(path); statErr == nil {
		if info.IsDir() {
			m.overlay.dataTransfer = nil
			m.setStatus("export failed: target is a directory")
			return m, nil
		}
		transfer.confirm = yesNoConfirmation("Overwrite file?", path, "overwrite")
		return m, nil
	}
	pending := exportPending{path: path, format: format, columns: transfer.exportColumns, rows: transfer.exportRows}
	m.overlay.dataTransfer = nil
	return m, m.executeExport(pending)
}

func (m Model) executeExport(pending exportPending) tea.Cmd {
	return func() tea.Msg {
		data, err := datamove.Encode(pending.format, pending.columns, pending.rows)
		if err == nil {
			err = datamove.WriteFile(pending.path, data)
		}
		return transferDoneMsg{mode: transferExport, path: pending.path, format: pending.format, rows: len(pending.rows), err: err}
	}
}

func (m Model) submitImportTransfer(transfer *dataTransferForm) (tea.Model, tea.Cmd) {
	format, err := datamove.ParseFormat(transfer.format)
	if err != nil {
		m.overlay.dataTransfer = nil
		m.setStatus(safeText(err.Error()))
		return m, nil
	}
	path, err := datamove.ExpandPath(transfer.path)
	if err != nil {
		m.overlay.dataTransfer = nil
		m.setStatus(safeText("import failed: " + err.Error()))
		return m, nil
	}
	target := strings.TrimSpace(transfer.target)
	if target == "" {
		target = m.SelectedTable
	}
	if target == "" {
		m.overlay.dataTransfer = nil
		m.setStatus("import failed: target table is required")
		return m, nil
	}
	if m.ReadOnly {
		m.overlay.dataTransfer = nil
		m.setStatus("connection is read-only")
		return m, nil
	}
	capabilities := m.writeCapabilities()
	writer := m.rowWriter()
	documentWriter := m.documentWriter()
	documentCapability := capabilities.Document
	if writer == nil && (documentWriter == nil || documentCapability == nil) {
		m.overlay.dataTransfer = nil
		m.setStatus(safeText(m.rowWriteUnsupportedError().Error()))
		return m, nil
	}
	columns := append([]sharedsql.ColumnInfo(nil), m.schema.component.Structure.Columns...)
	m.overlay.dataTransfer = nil
	m.setStatus("importing " + safeText(path))
	startedAt := time.Now()
	ctx := m.appContext
	return m, func() tea.Msg {
		msg := transferDoneMsg{mode: transferImport, path: path, format: format, target: target, startedAt: startedAt}
		data, err := datamove.ReadFile(path)
		if err != nil {
			msg.err = err
			return msg
		}
		switch {
		case writer != nil:
			count, err := importRowsIntoTable(ctx, writer, target, columns, format, data)
			msg.rows, msg.err = count, err
		case documentWriter != nil && documentCapability != nil:
			count, err := importDocuments(ctx, documentWriter, *documentCapability, target, format, data)
			msg.rows, msg.err = count, err
		}
		return msg
	}
}

func importRowsIntoTable(ctx context.Context, writer sharedsql.RowWriter, table string, columns []sharedsql.ColumnInfo, format datamove.Format, data []byte) (int, error) {
	fileColumns, rows, err := datamove.Decode(format, data)
	if err != nil {
		return 0, err
	}
	canonical, err := importColumnMapping(fileColumns, columns, table)
	if err != nil {
		return 0, err
	}
	inserted := 0
	for rowIndex, row := range rows {
		values := make([]sharedsql.RowValue, 0, len(canonical))
		for i, name := range canonical {
			var value sharedsql.Value
			if i >= len(row) || row[i] == nil {
				value = sharedsql.Value{Kind: sharedsql.ValueNull}
			} else {
				value = sharedsql.Value{Kind: sharedsql.ValueString, String: *row[i]}
			}
			values = append(values, sharedsql.RowValue{Name: name, Value: value})
		}
		if err := ctx.Err(); err != nil {
			return inserted, err
		}
		if _, err := writer.InsertRow(ctx, table, values); err != nil {
			return inserted, fmt.Errorf("row %d: %w", rowIndex+1, err)
		}
		inserted++
	}
	return inserted, nil
}

// importColumnMapping maps file columns to the table's canonical column
// names case-insensitively. When the table structure is unknown the file
// columns are used verbatim.
func importColumnMapping(fileColumns []string, columns []sharedsql.ColumnInfo, table string) ([]string, error) {
	if len(columns) == 0 {
		return append([]string(nil), fileColumns...), nil
	}
	byName := make(map[string]string, len(columns))
	for _, column := range columns {
		byName[strings.ToLower(column.Name)] = column.Name
	}
	mapped := make([]string, len(fileColumns))
	for i, column := range fileColumns {
		name, ok := byName[strings.ToLower(strings.TrimSpace(column))]
		if !ok {
			return nil, fmt.Errorf("column %q not found in %s", column, table)
		}
		mapped[i] = name
	}
	return mapped, nil
}

func importDocuments(ctx context.Context, writer sharedsql.DocumentWriter, capability sharedsql.DocumentWriteCapability, collection string, format datamove.Format, data []byte) (int, error) {
	var documents [][]byte
	if format == datamove.FormatJSON {
		raw, err := datamove.DecodeDocuments(data)
		if err != nil {
			return 0, err
		}
		for _, document := range raw {
			documents = append(documents, document)
		}
	} else {
		columns, rows, err := datamove.Decode(format, data)
		if err != nil {
			return 0, err
		}
		for _, row := range rows {
			document, err := rowDocumentJSON(columns, row)
			if err != nil {
				return 0, err
			}
			documents = append(documents, document)
		}
	}
	inserted := 0
	for index, document := range documents {
		if err := ctx.Err(); err != nil {
			return inserted, err
		}
		payload := sharedsql.DocumentPayload{Format: capability.Format, Data: document}
		if _, err := writer.InsertDocument(ctx, collection, payload); err != nil {
			return inserted, fmt.Errorf("document %d: %w", index+1, err)
		}
		inserted++
	}
	return inserted, nil
}

func rowDocumentJSON(columns []string, row []*string) ([]byte, error) {
	var builder strings.Builder
	builder.WriteByte('{')
	for i, column := range columns {
		if i > 0 {
			builder.WriteByte(',')
		}
		key, err := json.Marshal(column)
		if err != nil {
			return nil, err
		}
		builder.Write(key)
		builder.WriteByte(':')
		if i >= len(row) || row[i] == nil {
			builder.WriteString("null")
			continue
		}
		value, err := json.Marshal(*row[i])
		if err != nil {
			return nil, err
		}
		builder.Write(value)
	}
	builder.WriteByte('}')
	return []byte(builder.String()), nil
}

func (m Model) updateTransferDone(message transferDoneMsg) (tea.Model, tea.Cmd) {
	switch message.mode {
	case transferExport:
		if message.err != nil {
			m.setStatus(safeText("export failed: " + message.err.Error()))
			return m, nil
		}
		m.setStatus(fmt.Sprintf("exported %d rows to %s (%s)", message.rows, message.path, strings.ToUpper(string(message.format))))
		return m, nil
	case transferImport:
		statement := fmt.Sprintf("IMPORT %s INTO %s", message.path, message.target)
		status := "success"
		if message.err != nil {
			status = "failed"
		}
		text := fmt.Sprintf("imported %d rows into %s", message.rows, message.target)
		if message.err != nil {
			text = "import failed: " + message.err.Error()
		}
		entry := queryLogEntry{
			StartedAt:  message.startedAt,
			Statement:  statement,
			Duration:   time.Since(message.startedAt),
			Message:    text,
			Status:     status,
			Replayable: false,
		}
		appendCmd := m.appendQueryLog(entry)
		if message.err != nil {
			m.setStatus(safeText("import failed: " + message.err.Error()))
			return m, appendCmd
		}
		m.setStatus(fmt.Sprintf("imported %d rows into %s", message.rows, message.target))
		if m.SelectedTable == message.target && m.Tab == tabBrowse {
			m.BrowsePage, m.browse.component.Loading = 0, true
			m.browse.component.PageTag++
			m.browse.component.Page = 0
			return m, tea.Batch(appendCmd, m.loadBrowse())
		}
		return m, appendCmd
	}
	return m, nil
}
