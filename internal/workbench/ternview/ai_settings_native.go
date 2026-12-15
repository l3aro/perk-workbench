package ternview

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode/utf16"

	"github.com/l3aro/perk-workbench/internal/ai"
	"github.com/stencil-hq/tern-sdk/go/tern"
	"github.com/stencil-hq/tern-sdk/go/tern/ui"
)

var canonicalAIRoles = []string{"assistant", "oracle", "spark"}

var aiAPIOptions = []string{"openai", "anthropic", "gemini", "openai-compatible"}

const aiModelAPIDefault = "__default__"

type aiSettingsState struct {
	section          string
	providers        []AIProviderConfig
	roles            []AIRoleConfig
	selectedProvider int
	selectedModel    int
	selectedRole     int
	form             *aiSettingsForm
	confirm          *aiSettingsConfirm
	err              string
	generation       uint64
}

type aiSettingsForm struct {
	kind   string // provider, model, role
	index  int    // -1 when adding; otherwise index in providers/models/roles
	title  string
	meta   string
	fields []aiFormField
	focus  int
	err    string
}

type aiSettingsConfirm struct {
	kind    string // provider, model, role
	index   int
	message string
	title   string
}

type aiFormField struct {
	key         string
	label       string
	placeholder string
	value       string
	kind        string // text, secret, select, multiline
	options     []string
	cursor      int
	revealed    bool
}

type aiModelRow struct {
	provider string
	model    string
	api      string
}

func aiFormFieldID(index int) string {
	return "layer.ai-form.field-" + strconv.Itoa(index)
}

func aiFormFieldKey(index int) string {
	return "field-" + strconv.Itoa(index)
}

func (v *viewer) focusAIFormField(form *aiSettingsForm) {
	if form == nil || form.focus < 0 || form.focus >= len(form.fields) {
		id := ""
		v.focusRequest = &id
		return
	}
	field := form.fields[form.focus]
	if field.kind == "select" {
		id := ""
		v.focusRequest = &id
		return
	}
	id := aiFormFieldID(form.focus)
	v.focusRequest = &id
}

func (v *viewer) openAISettings() bool {
	settings := v.defaultAISettings()
	if v.snapshot.LoadAISettings != nil {
		loaded, err := v.snapshot.LoadAISettings()
		if err != nil {
			v.aiSettings = &aiSettingsState{section: "providers", err: "Could not load AI configuration: " + err.Error()}
			v.focusAISettingsList()
			return true
		}
		if loaded != nil && (len(loaded.Providers) > 0 || len(loaded.Roles) > 0) {
			settings = normalizeAISettings(*loaded)
		}
	}
	v.aiSettings = &aiSettingsState{
		section:   "providers",
		providers: settings.Providers,
		roles:     settings.Roles,
	}
	v.focusAISettingsList()
	return true
}

func (v *viewer) focusAISettingsList() {
	id := ""
	v.focusRequest = &id
}

func (v *viewer) closeAISettings() {
	v.aiSettings = nil
	id := v.focusTarget()
	v.focusRequest = &id
}

func (v *viewer) defaultAISettings() *AISettings {
	return &AISettings{
		Providers: []AIProviderConfig{{
			ID: "openai", Name: "OpenAI", API: "openai",
			BaseURL: "https://api.openai.com/v1", APIKey: "env:OPENAI_API_KEY",
			Models: []string{"gpt-4o-mini"}, ModelAPIs: map[string]string{},
		}},
		Roles: []AIRoleConfig{{
			ID: "assistant", Name: "Assistant", Provider: "openai", Model: "gpt-4o-mini",
		}},
	}
}

func normalizeAISettings(settings AISettings) *AISettings {
	providers := make([]AIProviderConfig, 0, len(settings.Providers))
	for _, provider := range settings.Providers {
		provider.Models = append([]string(nil), provider.Models...)
		modelAPIs := make(map[string]string, len(provider.ModelAPIs))
		for model, api := range provider.ModelAPIs {
			if strings.TrimSpace(api) != "" {
				modelAPIs[model] = api
			}
		}
		provider.ModelAPIs = modelAPIs
		providers = append(providers, provider)
	}
	sort.Slice(providers, func(i, j int) bool { return providers[i].ID < providers[j].ID })
	byRole := make(map[string]AIRoleConfig, len(settings.Roles))
	for _, role := range settings.Roles {
		byRole[role.ID] = role
	}
	roles := make([]AIRoleConfig, len(canonicalAIRoles))
	for i, id := range canonicalAIRoles {
		role, ok := byRole[id]
		if !ok {
			role = AIRoleConfig{ID: id, Name: titleRole(id)}
		} else if role.Name == "" {
			role.Name = titleRole(id)
		}
		role.ID = id
		roles[i] = role
	}
	return &AISettings{Providers: providers, Roles: roles}
}

func titleRole(id string) string {
	if id == "" {
		return ""
	}
	return strings.ToUpper(id[:1]) + id[1:]
}

func (s *aiSettingsState) providerIndex(id string) int {
	for i, provider := range s.providers {
		if provider.ID == id {
			return i
		}
	}
	return -1
}

func (s *aiSettingsState) modelRows() []aiModelRow {
	var rows []aiModelRow
	for _, provider := range s.providers {
		for _, model := range provider.Models {
			rows = append(rows, aiModelRow{provider: provider.ID, model: model, api: provider.ModelAPIs[model]})
		}
	}
	return rows
}

func (s *aiSettingsState) selectedModelRow() (aiModelRow, bool) {
	rows := s.modelRows()
	if s.selectedModel < 0 || s.selectedModel >= len(rows) {
		return aiModelRow{}, false
	}
	return rows[s.selectedModel], true
}

func (s *aiSettingsState) clampSelections() {
	if len(s.providers) == 0 {
		s.selectedProvider = 0
	} else {
		s.selectedProvider = min(max(s.selectedProvider, 0), len(s.providers)-1)
	}
	rows := s.modelRows()
	if len(rows) == 0 {
		s.selectedModel = 0
	} else {
		s.selectedModel = min(max(s.selectedModel, 0), len(rows)-1)
	}
	if len(s.roles) == 0 {
		s.selectedRole = 0
	} else {
		s.selectedRole = min(max(s.selectedRole, 0), len(s.roles)-1)
	}
}

func (s *aiSettingsState) configuredRoles() int {
	count := 0
	for _, role := range s.roles {
		if strings.TrimSpace(role.Provider) != "" && strings.TrimSpace(role.Model) != "" {
			count++
		}
	}
	return count
}

func (v *viewer) nextProviderID() string {
	if v.aiSettings == nil {
		return "provider-1"
	}
	for i := 1; ; i++ {
		id := "provider-" + strconv.Itoa(i)
		if v.aiSettings.providerIndex(id) < 0 {
			return id
		}
	}
}

func (v *viewer) openAIProviderForm(index int) {
	state := v.aiSettings
	if state == nil {
		return
	}
	form := &aiSettingsForm{kind: "provider", index: index, title: "Add provider"}
	var provider AIProviderConfig
	if index >= 0 && index < len(state.providers) {
		provider = state.providers[index]
		form.title = "Edit provider"
	} else {
		provider = AIProviderConfig{
			ID: v.nextProviderID(), Name: "New provider", API: "openai",
			BaseURL: "https://api.openai.com/v1", APIKey: "env:OPENAI_API_KEY",
			Models: []string{}, ModelAPIs: map[string]string{},
		}
		index = -1
		form.index = -1
		provider.ID = v.nextProviderID()
	}
	apiOptions := append([]string(nil), aiAPIOptions...)
	if provider.API != "" && !slices.Contains(apiOptions, provider.API) {
		apiOptions = append(apiOptions, provider.API)
	}
	form.fields = []aiFormField{
		{key: "id", label: "Provider ID", placeholder: "openai", value: provider.ID, kind: "text", cursor: len([]rune(provider.ID))},
		{key: "name", label: "Display name", placeholder: "OpenAI", value: provider.Name, kind: "text", cursor: len([]rune(provider.Name))},
		{key: "api", label: "API driver", value: provider.API, kind: "select", options: apiOptions},
		{key: "base_url", label: "Base URL", placeholder: "https://api.openai.com/v1", value: provider.BaseURL, kind: "text", cursor: len([]rune(provider.BaseURL))},
		{key: "api_key", label: "Auth token / API key", placeholder: "env:OPENAI_API_KEY", value: provider.APIKey, kind: "secret", cursor: len([]rune(provider.APIKey))},
	}
	state.form = form
	state.err = ""
	v.focusAIFormField(form)
}

func (v *viewer) openAIModelForm(index int) {
	state := v.aiSettings
	if state == nil {
		return
	}
	rows := state.modelRows()
	if len(state.providers) == 0 {
		state.err = "Add a provider before adding models"
		return
	}
	providerID := state.providers[0].ID
	model := ""
	api := aiModelAPIDefault
	title := "Add model"
	if index >= 0 && index < len(rows) {
		row := rows[index]
		providerID, model = row.provider, row.model
		if row.api != "" {
			api = row.api
		}
		title = "Edit model"
	}
	providerIDs := make([]string, len(state.providers))
	for i, provider := range state.providers {
		providerIDs[i] = provider.ID
	}
	form := &aiSettingsForm{kind: "model", index: index, title: title}
	form.fields = []aiFormField{
		{key: "provider", label: "Provider", value: providerID, kind: "select", options: providerIDs},
		{key: "model", label: "Model ID", placeholder: "gpt-4o-mini", value: model, kind: "text", cursor: len([]rune(model))},
		{key: "api", label: "API driver override", value: api, kind: "select", options: append([]string{aiModelAPIDefault}, aiAPIOptions...)},
	}
	state.form = form
	state.err = ""
	v.focusAIFormField(form)
}

func (v *viewer) openAIRoleForm(index int) {
	state := v.aiSettings
	if state == nil {
		return
	}
	if len(state.providers) == 0 {
		state.err = "Add a provider before configuring roles"
		return
	}
	if index < 0 || index >= len(state.roles) {
		return
	}
	role := state.roles[index]
	if strings.TrimSpace(role.Name) == "" {
		role.Name = titleRole(role.ID)
	}
	providerID := role.Provider
	if providerID == "" || state.providerIndex(providerID) < 0 {
		providerID = state.providers[0].ID
	}
	provider := state.providers[state.providerIndex(providerID)]
	model := role.Model
	if model == "" || !slices.Contains(provider.Models, model) {
		model = ""
		if len(provider.Models) > 0 {
			model = provider.Models[0]
		}
	}
	if strings.TrimSpace(role.SystemPrompt) == "" {
		role.SystemPrompt = ai.DefaultAgentSystemPrompt
	}
	providerIDs := make([]string, len(state.providers))
	for i, p := range state.providers {
		providerIDs[i] = p.ID
	}
	title := "Configure " + role.ID
	if role.Provider != "" {
		title = "Edit role " + role.ID
	}
	form := &aiSettingsForm{kind: "role", index: index, title: title, meta: role.ID}
	form.fields = []aiFormField{
		{key: "name", label: "Display name", placeholder: titleRole(role.ID), value: role.Name, kind: "text", cursor: len([]rune(role.Name))},
		{key: "provider", label: "Provider", value: providerID, kind: "select", options: providerIDs},
		{key: "model", label: "Model", value: model, kind: "select", options: provider.Models},
		{key: "system_prompt", label: "System prompt", value: role.SystemPrompt, kind: "multiline", cursor: len([]rune(role.SystemPrompt))},
	}
	state.form = form
	state.err = ""
	v.focusAIFormField(form)
}

func (s *aiSettingsState) roleModelOptions(form *aiSettingsForm) {
	if form == nil || form.kind != "role" {
		return
	}
	providerID := form.fieldValue("provider")
	index := s.providerIndex(providerID)
	options := []string(nil)
	if index >= 0 {
		options = append(options, s.providers[index].Models...)
	}
	for i := range form.fields {
		if form.fields[i].key == "model" {
			form.fields[i].options = options
			if !slices.Contains(options, form.fields[i].value) {
				if len(options) > 0 {
					form.fields[i].value = options[0]
				} else {
					form.fields[i].value = ""
				}
			}
		}
	}
}

func (f *aiSettingsForm) fieldValue(key string) string {
	for _, field := range f.fields {
		if field.key == key {
			return field.value
		}
	}
	return ""
}

func (v *viewer) commitAIProviderForm(form *aiSettingsForm) {
	state := v.aiSettings
	id := strings.TrimSpace(form.fieldValue("id"))
	name := strings.TrimSpace(form.fieldValue("name"))
	api := strings.TrimSpace(form.fieldValue("api"))
	baseURL := strings.TrimSpace(form.fieldValue("base_url"))
	apiKey := strings.TrimSpace(form.fieldValue("api_key"))
	if id == "" || name == "" || api == "" || baseURL == "" || apiKey == "" {
		form.err = "Provider ID, display name, API driver, base URL and auth token are required"
		return
	}
	if existing := state.providerIndex(id); existing >= 0 && (form.index < 0 || existing != form.index) {
		form.err = fmt.Sprintf("Provider %q already exists", id)
		return
	}
	if form.index >= 0 && form.index < len(state.providers) {
		old := state.providers[form.index]
		provider := old
		provider.ID, provider.Name, provider.API, provider.BaseURL, provider.APIKey = id, name, api, baseURL, apiKey
		state.providers[form.index] = provider
		if old.ID != id {
			for i := range state.roles {
				if state.roles[i].Provider == old.ID {
					state.roles[i].Provider = id
				}
			}
		}
		state.selectedProvider = form.index
	} else {
		state.providers = append(state.providers, AIProviderConfig{
			ID: id, Name: name, API: api, BaseURL: baseURL, APIKey: apiKey,
			Models: []string{}, ModelAPIs: map[string]string{},
		})
		state.selectedProvider = len(state.providers) - 1
	}
	sort.Slice(state.providers, func(i, j int) bool { return state.providers[i].ID < state.providers[j].ID })
	for i := range state.providers {
		if state.providers[i].ID == id {
			state.selectedProvider = i
			break
		}
	}
	state.form = nil
	state.err = ""
	v.focusAISettingsList()
}

func (v *viewer) commitAIModelForm(form *aiSettingsForm) {
	state := v.aiSettings
	providerID := strings.TrimSpace(form.fieldValue("provider"))
	model := strings.TrimSpace(form.fieldValue("model"))
	api := form.fieldValue("api")
	if api == aiModelAPIDefault {
		api = ""
	}
	if providerID == "" {
		form.err = "Choose a provider"
		return
	}
	pIndex := state.providerIndex(providerID)
	if pIndex < 0 {
		form.err = fmt.Sprintf("Provider %q does not exist", providerID)
		return
	}
	if model == "" {
		form.err = "Model ID is required"
		return
	}
	rows := state.modelRows()
	oldProvider, oldModel := "", ""
	if form.index >= 0 && form.index < len(rows) {
		oldProvider, oldModel = rows[form.index].provider, rows[form.index].model
	}
	provider := &state.providers[pIndex]
	if oldProvider == providerID && oldModel == model {
		// Updating only the API override.
	} else if slices.Contains(provider.Models, model) {
		form.err = fmt.Sprintf("Model %q already exists for provider %q", model, providerID)
		return
	}
	if oldProvider != "" {
		oldIndex := state.providerIndex(oldProvider)
		if oldIndex >= 0 {
			old := &state.providers[oldIndex]
			old.Models = removeString(old.Models, oldModel)
			if old.ModelAPIs != nil {
				delete(old.ModelAPIs, oldModel)
			}
			if old.ID == providerID {
				provider = &state.providers[pIndex]
			} else if old.ModelAPIs == nil {
				old.ModelAPIs = map[string]string{}
			}
		}
	}
	if !slices.Contains(provider.Models, model) {
		provider.Models = append(provider.Models, model)
	}
	if api == "" {
		delete(provider.ModelAPIs, model)
	} else {
		if provider.ModelAPIs == nil {
			provider.ModelAPIs = map[string]string{}
		}
		provider.ModelAPIs[model] = api
	}
	if oldProvider != "" && oldModel != "" && (oldProvider != providerID || oldModel != model) {
		for i := range state.roles {
			if state.roles[i].Provider == oldProvider && state.roles[i].Model == oldModel {
				state.roles[i].Provider, state.roles[i].Model = providerID, model
			}
		}
	}
	state.form = nil
	state.err = ""
	for i, row := range state.modelRows() {
		if row.provider == providerID && row.model == model {
			state.selectedModel = i
			break
		}
	}
	state.clampSelections()
	v.focusAISettingsList()
}

func removeString(values []string, target string) []string {
	out := values[:0]
	for _, value := range values {
		if value != target {
			out = append(out, value)
		}
	}
	return out
}

func (v *viewer) commitAIRoleForm(form *aiSettingsForm) {
	state := v.aiSettings
	if form.index < 0 || form.index >= len(state.roles) {
		return
	}
	name := strings.TrimSpace(form.fieldValue("name"))
	providerID := strings.TrimSpace(form.fieldValue("provider"))
	model := strings.TrimSpace(form.fieldValue("model"))
	prompt := form.fieldValue("system_prompt")
	if name == "" {
		form.err = "Display name is required"
		return
	}
	if providerID == "" || model == "" {
		form.err = "Choose a provider and model for this role"
		return
	}
	pIndex := state.providerIndex(providerID)
	if pIndex < 0 {
		form.err = fmt.Sprintf("Provider %q does not exist", providerID)
		return
	}
	if !slices.Contains(state.providers[pIndex].Models, model) {
		form.err = fmt.Sprintf("Model %q is not configured for provider %q", model, providerID)
		return
	}
	role := state.roles[form.index]
	role.Name, role.Provider, role.Model, role.SystemPrompt = name, providerID, model, prompt
	state.roles[form.index] = role
	state.form = nil
	state.err = ""
	state.selectedRole = form.index
	v.focusAISettingsList()
}

func (v *viewer) commitAIForm(ctx context.Context) {
	state := v.aiSettings
	if state == nil || state.form == nil {
		return
	}
	form := state.form
	switch form.kind {
	case "provider":
		v.commitAIProviderForm(form)
	case "model":
		v.commitAIModelForm(form)
	case "role":
		v.commitAIRoleForm(form)
	}
}

func (v *viewer) editSelectedAISettings() {
	state := v.aiSettings
	if state == nil {
		return
	}
	switch state.section {
	case "providers":
		v.openAIProviderForm(state.selectedProvider)
	case "models":
		if len(state.providers) == 0 {
			state.err = "Add a provider before adding models"
			return
		}
		if _, ok := state.selectedModelRow(); ok {
			v.openAIModelForm(state.selectedModel)
		} else {
			v.openAIModelForm(-1)
		}
	case "roles":
		v.openAIRoleForm(state.selectedRole)
	}
}

func (v *viewer) requestDeleteAISelection() {
	state := v.aiSettings
	if state == nil {
		return
	}
	state.err = ""
	switch state.section {
	case "providers":
		provider, ok := stateSelectedProvider(state)
		if !ok {
			return
		}
		for _, role := range state.roles {
			if role.Provider == provider.ID {
				state.err = fmt.Sprintf("Provider %q is used by role %q; reassign or remove that role first", provider.ID, role.ID)
				return
			}
		}
		state.generation++
		state.confirm = &aiSettingsConfirm{kind: "provider", index: state.selectedProvider, title: "Delete provider?", message: fmt.Sprintf("Delete provider %q and its %d model(s)? This cannot be undone.", provider.ID, len(provider.Models))}
	case "models":
		row, ok := state.selectedModelRow()
		if !ok {
			return
		}
		for _, role := range state.roles {
			if role.Provider == row.provider && role.Model == row.model {
				state.err = fmt.Sprintf("Model %q is used by role %q; reassign or remove that role first", row.model, role.ID)
				return
			}
		}
		state.generation++
		state.confirm = &aiSettingsConfirm{kind: "model", index: state.selectedModel, title: "Delete model?", message: fmt.Sprintf("Delete model %q from provider %q? This cannot be undone.", row.model, row.provider)}
	case "roles":
		role, ok := stateSelectedRole(state)
		if !ok {
			return
		}
		if role.ID == "assistant" {
			state.err = "assistant is required and cannot be removed"
			return
		}
		if role.Provider == "" && role.Model == "" {
			state.err = fmt.Sprintf("Role %q is not configured", role.ID)
			return
		}
		state.generation++
		state.confirm = &aiSettingsConfirm{kind: "role", index: state.selectedRole, title: "Remove role?", message: fmt.Sprintf("Remove role %q from the user configuration?", role.ID)}
	}
}

func stateSelectedProvider(state *aiSettingsState) (*AIProviderConfig, bool) {
	if state.selectedProvider < 0 || state.selectedProvider >= len(state.providers) {
		return nil, false
	}
	return &state.providers[state.selectedProvider], true
}

func stateSelectedRole(state *aiSettingsState) (*AIRoleConfig, bool) {
	if state.selectedRole < 0 || state.selectedRole >= len(state.roles) {
		return nil, false
	}
	return &state.roles[state.selectedRole], true
}

func (v *viewer) confirmDeleteAISelection() {
	state := v.aiSettings
	if state == nil || state.confirm == nil {
		return
	}
	confirm := state.confirm
	state.confirm = nil
	switch confirm.kind {
	case "provider":
		if confirm.index >= 0 && confirm.index < len(state.providers) {
			state.providers = append(state.providers[:confirm.index], state.providers[confirm.index+1:]...)
		}
	case "model":
		rows := state.modelRows()
		if confirm.index >= 0 && confirm.index < len(rows) {
			row := rows[confirm.index]
			if pIndex := state.providerIndex(row.provider); pIndex >= 0 {
				provider := &state.providers[pIndex]
				provider.Models = removeString(provider.Models, row.model)
				delete(provider.ModelAPIs, row.model)
			}
		}
	case "role":
		if confirm.index >= 0 && confirm.index < len(state.roles) {
			state.roles[confirm.index] = AIRoleConfig{ID: state.roles[confirm.index].ID, Name: titleRole(state.roles[confirm.index].ID)}
		}
	}
	state.clampSelections()
	state.err = ""
	v.focusAISettingsList()
}

func (v *viewer) saveAISettings(ctx context.Context) bool {
	state := v.aiSettings
	if state == nil {
		return false
	}
	assistantConfigured := false
	for _, role := range state.roles {
		if role.ID == "assistant" && strings.TrimSpace(role.Provider) != "" && strings.TrimSpace(role.Model) != "" {
			assistantConfigured = true
		}
	}
	if !assistantConfigured {
		state.err = "Configure the assistant role before saving"
		return false
	}
	if v.snapshot.SaveAISettings == nil {
		state.err = "AI settings cannot be saved in this session"
		return false
	}
	settings := AISettings{Providers: append([]AIProviderConfig(nil), state.providers...), Roles: append([]AIRoleConfig(nil), state.roles...)}
	for i := range settings.Providers {
		settings.Providers[i].Models = append([]string(nil), settings.Providers[i].Models...)
		settings.Providers[i].ModelAPIs = make(map[string]string, len(settings.Providers[i].ModelAPIs))
		for model, api := range state.providers[i].ModelAPIs {
			if strings.TrimSpace(api) != "" {
				settings.Providers[i].ModelAPIs[model] = api
			}
		}
	}
	if err := v.snapshot.SaveAISettings(ctx, settings); err != nil {
		state.err = err.Error()
		return false
	}
	v.message = "AI configuration saved and activated"
	v.closeAISettings()
	return true
}

func (v *viewer) aiSettingsOverlay() tern.Element {
	state := v.aiSettings
	if state == nil {
		return nil
	}
	if state.confirm != nil {
		return confirmSpec{
			Key:         fmt.Sprintf("ai-delete-confirm-%d", state.generation),
			Title:       state.confirm.title,
			Icon:        ui.IconTrash,
			Body:        []tern.Element{ui.Text{Text: state.confirm.message}},
			AcceptLabel: "Delete",
			Danger:      true,
			AcceptKey:   "enter",
		}.overlay()
	}
	if state.form != nil {
		return v.aiFormOverlay(state.form)
	}
	state.clampSelections()
	body := tern.Nodes{
		ui.Text{Spans: []ui.Span{{T: "Providers define endpoints and credentials. Models belong to a provider and may override its API driver. Roles choose a provider and model for assistant routing.", S: "muted"}}},
	}
	providersCount := len(state.providers)
	modelsCount := len(state.modelRows())
	configuredRoles := state.configuredRoles()
	body = append(body, ui.Tabs{
		Common: ui.Common{Key: "section"},
		Active: state.section,
		Items: []ui.Tab{
			{ID: "providers", Label: ui.T(fmt.Sprintf("Providers (%d)", providersCount))},
			{ID: "models", Label: ui.T(fmt.Sprintf("Models (%d)", modelsCount))},
			{ID: "roles", Label: ui.T(fmt.Sprintf("Roles (%d/3)", configuredRoles))},
		},
	})
	switch state.section {
	case "providers":
		body = append(body, v.aiProvidersSection(state)...)
	case "models":
		body = append(body, v.aiModelsSection(state)...)
	case "roles":
		body = append(body, v.aiRolesSection(state)...)
	}
	if state.err != "" {
		body = append(body, ui.Text{Spans: []ui.Span{{T: state.err, S: "error"}}})
	}
	foot := ui.Row{Common: ui.Common{Key: "foot"}, Gap: ui.GapSM, Justify: ui.JustifyEnd, Children: tern.Nodes{
		ui.Button{Common: ui.Common{Key: "cancel"}, Text: "Cancel", Variant: ui.ButtonQuiet, Keys: []string{"escape"}},
		ui.Button{Common: ui.Common{Key: "save"}, Text: "Save & activate", Variant: ui.ButtonPrimary, Keys: []string{"ctrl", "s"}},
	}}
	return ui.Overlay{
		Common:   ui.Common{Key: "ai-settings", Role: "ai.settings-overlay"},
		Modal:    true,
		Size:     ui.SizeLG,
		Icon:     ui.IconBrain,
		Head:     ui.T("AI settings"),
		Meta:     ui.T("User layer · providers → models → roles"),
		Foot:     foot,
		Children: body,
	}
}

func aiTableRowID(prefix string, index int) string {
	return prefix + "-" + strconv.Itoa(index)
}

func aiEditCell() ui.ButtonCell {
	return ui.ButtonCell{Text: "Edit", Act: "edit", Icon: ui.IconPen, Keys: []string{"enter"}}
}

func aiDeleteCell() ui.ButtonCell {
	return ui.ButtonCell{Text: "Delete", Act: "delete", Icon: ui.IconTrash, Variant: ui.ButtonDanger, Keys: []string{"d"}}
}

func aiTableSection(id string) string {
	rest, ok := strings.CutPrefix(id, "layer.ai-settings.")
	if !ok {
		return ""
	}
	switch rest {
	case "providers", "models", "roles":
		return rest
	}
	return ""
}

func (v *viewer) aiProvidersSection(state *aiSettingsState) tern.Nodes {
	table := ui.Table{
		Common:     ui.Common{Key: "providers", Role: "ai.settings-table"},
		Selectable: true,
		Empty:      ui.T("No providers yet — choose “Add provider” to add one."),
		Cols: []ui.Column{
			{ID: "provider", Head: ui.T("Provider"), Mono: true, Priority: 95, Truncate: ui.TruncateEnd},
			{ID: "api", Head: ui.T("API driver"), Priority: 85, Truncate: ui.TruncateEnd},
			{ID: "base_url", Head: ui.T("Base URL"), Mono: true, Grow: 1, Priority: 100, Truncate: ui.TruncateEnd},
			{ID: "edit", Head: ui.T(""), Align: ui.AlignEnd, Priority: 90},
			{ID: "actions", Head: ui.T("Actions"), Align: ui.AlignEnd, Priority: 90},
		},
	}
	if state.selectedProvider >= 0 && state.selectedProvider < len(state.providers) {
		table.Selected = aiTableRowID("provider", state.selectedProvider)
	}
	for i, provider := range state.providers {
		table.Rows = append(table.Rows, ui.TableRow{
			ID:    aiTableRowID("provider", i),
			Title: provider.Name,
			Cells: map[string]ui.Cell{
				"provider": ui.TextCell{Text: ui.T(provider.ID)},
				"api":      ui.TextCell{Text: ui.T(provider.API)},
				"base_url": ui.TextCell{Text: ui.T(provider.BaseURL)},
				"edit":     aiEditCell(),
				"actions":  aiDeleteCell(),
			},
		})
	}
	nodes := tern.Nodes{table}
	nodes = append(nodes, ui.Row{Common: ui.Common{Key: "actions"}, Gap: ui.GapSM, Wrap: true, Children: tern.Nodes{
		compactButton(ui.Button{Common: ui.Common{Key: "add"}, Text: "Add provider", Keys: []string{"a"}}),
	}})
	return nodes
}

func (v *viewer) aiModelsSection(state *aiSettingsState) tern.Nodes {
	rows := state.modelRows()
	empty := "No models yet — choose “Add model” to add one."
	if len(state.providers) == 0 {
		empty = "Add a provider first, then add its models."
	}
	table := ui.Table{
		Common:     ui.Common{Key: "models", Role: "ai.settings-table"},
		Selectable: true,
		Empty:      ui.T(empty),
		Cols: []ui.Column{
			{ID: "provider", Head: ui.T("Provider"), Mono: true, Priority: 100, Truncate: ui.TruncateEnd},
			{ID: "model", Head: ui.T("Model"), Mono: true, Grow: 1, Priority: 90, Truncate: ui.TruncateEnd},
			{ID: "api", Head: ui.T("API driver"), Priority: 40, Truncate: ui.TruncateEnd},
			{ID: "source", Head: ui.T("Source"), Priority: 20},
			{ID: "edit", Head: ui.T(""), Align: ui.AlignEnd, Priority: 85},
			{ID: "actions", Head: ui.T("Actions"), Align: ui.AlignEnd, Priority: 80},
		},
	}
	if state.selectedModel >= 0 && state.selectedModel < len(rows) {
		table.Selected = aiTableRowID("model", state.selectedModel)
	}
	for i, row := range rows {
		effectiveAPI := row.api
		source := ui.BadgeCell{Text: "override", Tone: ui.ToneAccent, Title: "This model overrides the provider API driver"}
		if effectiveAPI == "" {
			source = ui.BadgeCell{Text: "default", Tone: ui.ToneMuted, Title: "Uses the provider API driver"}
			if pIndex := state.providerIndex(row.provider); pIndex >= 0 {
				effectiveAPI = state.providers[pIndex].API
			}
		}
		table.Rows = append(table.Rows, ui.TableRow{
			ID: aiTableRowID("model", i),
			Cells: map[string]ui.Cell{
				"provider": ui.TextCell{Text: ui.T(row.provider)},
				"model":    ui.TextCell{Text: ui.T(row.model)},
				"api":      ui.TextCell{Text: ui.T(effectiveAPI)},
				"source":   source,
				"edit":     aiEditCell(),
				"actions":  aiDeleteCell(),
			},
		})
	}
	nodes := tern.Nodes{table}
	nodes = append(nodes, ui.Row{Common: ui.Common{Key: "actions"}, Gap: ui.GapSM, Wrap: true, Children: tern.Nodes{
		compactButton(ui.Button{Common: ui.Common{Key: "add"}, Text: "Add model", Keys: []string{"a"}}),
	}})
	return nodes
}

func (v *viewer) aiRolesSection(state *aiSettingsState) tern.Nodes {
	table := ui.Table{
		Common:     ui.Common{Key: "roles", Role: "ai.settings-table"},
		Selectable: true,
		Cols: []ui.Column{
			{ID: "role", Head: ui.T("Role"), Mono: true, Priority: 100, Truncate: ui.TruncateEnd},
			{ID: "name", Head: ui.T("Name"), Priority: 50, Truncate: ui.TruncateEnd},
			{ID: "provider", Head: ui.T("Provider"), Mono: true, Priority: 60, Truncate: ui.TruncateEnd},
			{ID: "model", Head: ui.T("Model"), Mono: true, Grow: 1, Priority: 90, Truncate: ui.TruncateEnd},
			{ID: "status", Head: ui.T("Status"), Priority: 40},
			{ID: "edit", Head: ui.T(""), Align: ui.AlignEnd, Priority: 85},
			{ID: "actions", Head: ui.T("Actions"), Align: ui.AlignEnd, Priority: 80},
		},
	}
	if state.selectedRole >= 0 && state.selectedRole < len(state.roles) {
		table.Selected = aiTableRowID("role", state.selectedRole)
	}
	for i, role := range state.roles {
		configured := strings.TrimSpace(role.Provider) != "" && strings.TrimSpace(role.Model) != ""
		provider, model := "—", "—"
		status := ui.BadgeCell{Text: "not configured", Tone: ui.ToneWarning}
		if configured {
			provider, model = role.Provider, role.Model
			status = ui.BadgeCell{Text: "configured", Tone: ui.ToneSuccess}
		}
		if role.ID == "assistant" && !configured {
			status.Title = "The assistant role is required before saving"
		}
		deleteCell := aiDeleteCell()
		if role.ID == "assistant" {
			deleteCell.Disabled = ui.Off
		}
		table.Rows = append(table.Rows, ui.TableRow{
			ID: aiTableRowID("role", i),
			Cells: map[string]ui.Cell{
				"role":     ui.TextCell{Text: ui.T(role.ID)},
				"name":     ui.TextCell{Text: ui.T(role.Name)},
				"provider": ui.TextCell{Text: ui.T(provider)},
				"model":    ui.TextCell{Text: ui.T(model)},
				"status":   status,
				"edit":     aiEditCell(),
				"actions":  deleteCell,
			},
		})
	}
	return tern.Nodes{table}
}

func (v *viewer) aiFormOverlay(form *aiSettingsForm) tern.Element {
	body := tern.Nodes{}
	for i, field := range form.fields {
		label, style := field.label, "muted"
		if i == form.focus {
			label, style = "▸ "+field.label, "strong"
		}
		body = append(body, ui.Text{Spans: []ui.Span{{T: label, S: style}}})
		switch field.kind {
		case "select":
			options := make([]ui.SelectOption, len(field.options))
			for j, option := range field.options {
				display := option
				if option == aiModelAPIDefault {
					display = "Use provider default"
				}
				options[j] = ui.SelectOption{Value: option, Label: display}
			}
			body = append(body, ui.Select{
				Common:      ui.Common{Key: aiFormFieldKey(i), Aria: field.label},
				Value:       field.value,
				Options:     options,
				Placeholder: "Select…",
				Variant:     ui.SelectField,
			})
		case "secret":
			display := field.value
			runes := []rune(display)
			cursor := len(utf16.Encode(runes[:min(max(field.cursor, 0), len(runes))]))
			if !field.revealed {
				display = strings.Repeat("•", len(runes))
				cursor = len(utf16.Encode([]rune(display)[:min(max(field.cursor, 0), len(runes))]))
			}
			body = append(body,
				ui.Input{Common: ui.Common{Key: aiFormFieldKey(i), Aria: field.label}, Field: ui.Field{Text: display, Cursor: &cursor, Placeholder: ui.T(field.placeholder), Variant: ui.InputField}},
				compactButton(ui.Button{Common: ui.Common{Key: "reveal-" + strconv.Itoa(i)}, Text: revealLabel(field.revealed)}),
			)
		case "multiline":
			runes := []rune(field.value)
			cursor := len(utf16.Encode(runes[:min(max(field.cursor, 0), len(runes))]))
			body = append(body, ui.Editor{
				Common:   ui.Common{Key: aiFormFieldKey(i), Aria: field.label},
				Field:    ui.Field{Text: field.value, Cursor: &cursor, Placeholder: ui.T(field.placeholder), Variant: ui.InputField},
				MaxLines: 4,
			})
		default:
			runes := []rune(field.value)
			cursor := len(utf16.Encode(runes[:min(max(field.cursor, 0), len(runes))]))
			body = append(body, ui.Input{
				Common: ui.Common{Key: aiFormFieldKey(i), Aria: field.label},
				Field:  ui.Field{Text: field.value, Cursor: &cursor, Placeholder: ui.T(field.placeholder), Variant: ui.InputField},
			})
		}
	}
	if form.err != "" {
		body = append(body, ui.Text{Spans: []ui.Span{{T: form.err, S: "error"}}})
	}
	foot := ui.Row{Common: ui.Common{Key: "foot"}, Gap: ui.GapSM, Justify: ui.JustifyEnd, Children: tern.Nodes{
		ui.Button{Common: ui.Common{Key: "cancel"}, Text: "Back", Variant: ui.ButtonQuiet, Keys: []string{"escape"}},
		ui.Button{Common: ui.Common{Key: "save"}, Text: "Save", Variant: ui.ButtonPrimary, Keys: []string{"ctrl", "s"}},
	}}
	return ui.Overlay{
		Common:   ui.Common{Key: "ai-form"},
		Modal:    true,
		Size:     ui.SizeSM,
		Icon:     ui.IconPen,
		Head:     ui.T(form.title),
		Meta:     ui.T(form.meta),
		Foot:     foot,
		Children: body,
	}
}

func revealLabel(revealed bool) string {
	if revealed {
		return "Hide"
	}
	return "Show"
}

func (v *viewer) aiSettingsInput(ctx context.Context, input tern.Input) bool {
	state := v.aiSettings
	if state == nil {
		return false
	}
	if state.confirm != nil {
		prefix := fmt.Sprintf("layer.ai-delete-confirm-%d.foot.", state.generation)
		switch e := input.(type) {
		case tern.Key:
			switch {
			case e.Is("escape"), e.Is("n"):
				state.confirm = nil
				return true
			case e.Is("enter"), e.Is("y"):
				v.confirmDeleteAISelection()
				return true
			}
		case *tern.Action:
			switch e.ID {
			case prefix + "accept":
				v.confirmDeleteAISelection()
				return true
			case prefix + "cancel":
				state.confirm = nil
				return true
			}
		}
		return false
	}
	if state.form != nil {
		return v.aiFormInput(ctx, state.form, input)
	}
	switch e := input.(type) {
	case tern.Key:
		return v.aiSettingsKey(ctx, state, e)
	case *tern.Select:
		if e.ID == "layer.ai-settings.section" {
			switch e.Item {
			case "providers", "models", "roles":
				state.section, state.err = e.Item, ""
				return true
			}
			return false
		}
		return v.aiSettingsTableRow(state, e.ID, e.Item, false)
	case *tern.Activate:
		return v.aiSettingsTableRow(state, e.ID, e.Item, true)
	case *tern.Action:
		switch e.Act {
		case "edit":
			return v.aiSettingsTableEdit(state, e.ID, e.Item)
		case "delete":
			return v.aiSettingsTableDelete(state, e.ID, e.Item)
		}
		switch e.ID {
		case "layer.ai-settings.foot.cancel":
			v.closeAISettings()
			return true
		case "layer.ai-settings.foot.save":
			v.saveAISettings(ctx)
			return true
		case "layer.ai-settings.actions.add":
			v.openAISettingsAdd()
			return true
		}
	}
	return false
}

func aiSettingsRowIndex(state *aiSettingsState, section, itemID string) (int, bool) {
	var prefix string
	var limit int
	switch section {
	case "providers":
		prefix, limit = "provider-", len(state.providers)
	case "models":
		prefix, limit = "model-", len(state.modelRows())
	case "roles":
		prefix, limit = "role-", len(state.roles)
	default:
		return 0, false
	}
	raw, ok := strings.CutPrefix(itemID, prefix)
	if !ok {
		return 0, false
	}
	index, err := strconv.Atoi(raw)
	if err != nil || index < 0 || index >= limit {
		return 0, false
	}
	return index, true
}

func (v *viewer) aiSettingsSelectRow(state *aiSettingsState, eventID, itemID string) bool {
	section := aiTableSection(eventID)
	if section == "" {
		section = state.section
	}
	if section != state.section {
		return false
	}
	index, ok := aiSettingsRowIndex(state, section, itemID)
	if !ok {
		return false
	}
	state.err = ""
	switch section {
	case "providers":
		state.selectedProvider = index
	case "models":
		state.selectedModel = index
	case "roles":
		state.selectedRole = index
	}
	return true
}

func (v *viewer) aiSettingsTableRow(state *aiSettingsState, eventID, itemID string, activate bool) bool {
	section := aiTableSection(eventID)
	if section == "" || section != state.section {
		return false
	}
	if !v.aiSettingsSelectRow(state, eventID, itemID) {
		return false
	}
	if activate {
		v.editSelectedAISettings()
	}
	return true
}

func (v *viewer) aiSettingsTableEdit(state *aiSettingsState, eventID, itemID string) bool {
	if !v.aiSettingsSelectRow(state, eventID, itemID) {
		return false
	}
	v.editSelectedAISettings()
	return true
}

// aiSettingsTableDelete handles a row's Delete button: select that row, then
// run the same guarded delete/confirm flow as the keyboard shortcut.
func (v *viewer) aiSettingsTableDelete(state *aiSettingsState, eventID, itemID string) bool {
	if !v.aiSettingsSelectRow(state, eventID, itemID) {
		return false
	}
	v.requestDeleteAISelection()
	return true
}

func (v *viewer) openAISettingsAdd() {
	state := v.aiSettings
	if state == nil {
		return
	}
	switch state.section {
	case "providers":
		v.openAIProviderForm(-1)
	case "models":
		v.openAIModelForm(-1)
	case "roles":
		// Roles are fixed to the three routed IDs; configure the selected slot.
		v.openAIRoleForm(state.selectedRole)
	}
}

func (v *viewer) aiSettingsKey(ctx context.Context, state *aiSettingsState, key tern.Key) bool {
	state.clampSelections()
	switch {
	case key.Is("escape"):
		v.closeAISettings()
		return true
	case key.Is("ctrl+s"):
		v.saveAISettings(ctx)
		return true
	case key.Is("tab"), key.Is("shift+tab"):
		if key.Is("shift+tab") {
			state.section = aiSectionCycle(state.section, -1)
		} else {
			state.section = aiSectionCycle(state.section, 1)
		}
		state.err = ""
		return true
	}
	switch state.section {
	case "providers":
		switch {
		case key.Is("up"), key.Is("k"):
			state.selectedProvider = max(0, state.selectedProvider-1)
			return true
		case key.Is("down"), key.Is("j"):
			state.selectedProvider = min(max(0, len(state.providers)-1), state.selectedProvider+1)
			return true
		case key.Is("enter"):
			if _, ok := stateSelectedProvider(state); ok {
				v.openAIProviderForm(state.selectedProvider)
				return true
			}
		case key.Is("a"):
			v.openAIProviderForm(-1)
			return true
		case key.Is("d"):
			v.requestDeleteAISelection()
			return true
		}
	case "models":
		rows := state.modelRows()
		switch {
		case key.Is("up"), key.Is("k"):
			state.selectedModel = max(0, state.selectedModel-1)
			return true
		case key.Is("down"), key.Is("j"):
			state.selectedModel = min(max(0, len(rows)-1), state.selectedModel+1)
			return true
		case key.Is("enter"):
			if _, ok := state.selectedModelRow(); ok {
				v.openAIModelForm(state.selectedModel)
				return true
			}
		case key.Is("a"):
			v.openAIModelForm(-1)
			return true
		case key.Is("d"):
			v.requestDeleteAISelection()
			return true
		}
	case "roles":
		switch {
		case key.Is("up"), key.Is("k"):
			state.selectedRole = max(0, state.selectedRole-1)
			return true
		case key.Is("down"), key.Is("j"):
			state.selectedRole = min(max(0, len(state.roles)-1), state.selectedRole+1)
			return true
		case key.Is("enter"):
			v.openAIRoleForm(state.selectedRole)
			return true
		case key.Is("d"):
			v.requestDeleteAISelection()
			return true
		}
	}
	return false
}

func aiSectionCycle(section string, delta int) string {
	sections := []string{"providers", "models", "roles"}
	index := slices.Index(sections, section)
	if index < 0 {
		index = 0
	}
	return sections[(index+delta+len(sections))%len(sections)]
}

func (v *viewer) aiFormInput(ctx context.Context, form *aiSettingsForm, input tern.Input) bool {
	state := v.aiSettings
	if state == nil {
		return false
	}
	switch e := input.(type) {
	case tern.Key:
		switch {
		case e.Is("escape"):
			state.form = nil
			state.err = ""
			v.focusAISettingsList()
			return true
		case e.Is("ctrl+s"), e.Is("ctrl+enter"):
			v.commitAIForm(ctx)
			return true
		case e.Is("tab"), e.Is("shift+tab"):
			delta := 1
			if e.Is("shift+tab") {
				delta = -1
			}
			form.focus = (form.focus + delta + len(form.fields)) % len(form.fields)
			if form.focus >= 0 && form.focus < len(form.fields) {
				form.fields[form.focus].cursor = len([]rune(form.fields[form.focus].value))
			}
			v.focusAIFormField(form)
			return true
		case e.Is("up"):
			form.focus = (form.focus - 1 + len(form.fields)) % len(form.fields)
			if form.focus >= 0 && form.focus < len(form.fields) {
				form.fields[form.focus].cursor = len([]rune(form.fields[form.focus].value))
			}
			v.focusAIFormField(form)
			return true
		case e.Is("down"):
			form.focus = (form.focus + 1) % len(form.fields)
			if form.focus >= 0 && form.focus < len(form.fields) {
				form.fields[form.focus].cursor = len([]rune(form.fields[form.focus].value))
			}
			v.focusAIFormField(form)
			return true
		case e.Is("enter"):
			if form.focus >= 0 && form.focus < len(form.fields) && form.fields[form.focus].kind == "multiline" {
				field := &form.fields[form.focus]
				value := []rune(field.value)
				cursor := min(max(field.cursor, 0), len(value))
				value = append(append(append([]rune(nil), value[:cursor]...), '\n'), value[cursor:]...)
				field.value, field.cursor = string(value), cursor+1
				form.err = ""
				return true
			}
			v.commitAIForm(ctx)
			return true
		}
		if form.focus < 0 || form.focus >= len(form.fields) {
			return false
		}
		field := &form.fields[form.focus]
		if field.kind == "select" {
			return false
		}
		value := []rune(field.value)
		cursor := min(max(field.cursor, 0), len(value))
		switch {
		case e.Text != "" && !e.Ctrl && !e.Alt && !e.Meta:
			insert := []rune(e.Text)
			if field.kind != "multiline" {
				insert = []rune(strings.NewReplacer("\n", "", "\r", "").Replace(e.Text))
			}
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
		field.value, field.cursor, form.err = string(value), max(0, min(len(value), cursor)), ""
		return true
	case *tern.Edit:
		return v.editAIFormField(form, e)
	case *tern.Change:
		if index, ok := strings.CutPrefix(e.ID, "layer.ai-form.field-"); ok {
			if i, err := strconv.Atoi(index); err == nil && i >= 0 && i < len(form.fields) {
				field := &form.fields[i]
				if field.kind == "select" {
					if value, ok := e.Value.(string); ok {
						field.value = value
						form.focus = i
						v.focusAIFormField(form)
						if form.kind == "role" {
							state.roleModelOptions(form)
						}
						form.err = ""
						return true
					}
				}
			}
		}
	case *tern.Focus:
		if index, ok := strings.CutPrefix(e.ID, "layer.ai-form.field-"); ok {
			if i, err := strconv.Atoi(index); err == nil && i >= 0 && i < len(form.fields) {
				form.focus = i
				form.fields[i].cursor = len([]rune(form.fields[i].value))
				if form.fields[i].kind != "select" {
					v.focusAIFormField(form)
				}
				return true
			}
		}
	case *tern.Action:
		switch {
		case e.ID == "layer.ai-form.foot.cancel":
			state.form = nil
			state.err = ""
			v.focusAISettingsList()
			return true
		case e.ID == "layer.ai-form.foot.save":
			v.commitAIForm(ctx)
			return true
		}
		if index, ok := strings.CutPrefix(e.ID, "layer.ai-form.reveal-"); ok {
			if i, err := strconv.Atoi(index); err == nil && i >= 0 && i < len(form.fields) && form.fields[i].kind == "secret" {
				form.fields[i].revealed = !form.fields[i].revealed
				return true
			}
		}
		if index, ok := strings.CutPrefix(e.ID, "layer.ai-form.field-"); ok {
			if i, err := strconv.Atoi(index); err == nil && i >= 0 && i < len(form.fields) && form.fields[i].kind != "select" {
				form.focus = i
				form.fields[i].cursor = len([]rune(form.fields[i].value))
				v.focusAIFormField(form)
				return true
			}
		}
	}
	return false
}

func (v *viewer) editAIFormField(form *aiSettingsForm, e *tern.Edit) bool {
	index, ok := strings.CutPrefix(e.ID, "layer.ai-form.field-")
	if !ok {
		return false
	}
	i, err := strconv.Atoi(index)
	if err != nil || i < 0 || i >= len(form.fields) {
		return false
	}
	field := &form.fields[i]
	if field.kind == "select" {
		return false
	}
	value := []rune(field.value)
	display := value
	if field.kind == "secret" && !field.revealed {
		display = []rune(strings.Repeat("•", len(value)))
	}
	if e.Len != len(utf16.Encode(display)) {
		return false
	}
	from, ok := runeOffset(display, e.From)
	if !ok {
		return false
	}
	to, ok := runeOffset(display, e.To)
	if !ok || to < from {
		return false
	}
	insert := []rune(e.Text)
	if field.kind != "multiline" {
		insert = []rune(strings.NewReplacer("\n", "", "\r", "").Replace(e.Text))
	}
	next := append(append(append([]rune(nil), value[:from]...), insert...), value[to:]...)
	editedDisplay := display
	if field.kind == "secret" && !field.revealed {
		editedDisplay = append(append(append([]rune(nil), display[:from]...), insert...), display[to:]...)
	} else {
		editedDisplay = next
	}
	cursor, ok := runeOffset(editedDisplay, e.Cursor)
	if !ok {
		return false
	}
	field.value, field.cursor, form.focus, form.err = string(next), cursor, i, ""
	v.focusAIFormField(form)
	return true
}
