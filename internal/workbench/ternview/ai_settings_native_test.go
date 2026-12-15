package ternview

import (
	"context"
	"testing"

	"github.com/stencil-hq/tern-sdk/go/tern"
	"github.com/stencil-hq/tern-sdk/go/tern/ui"
)

func settingsTestViewer(settings AISettings, save func(context.Context, AISettings) error) *viewer {
	return newViewer(Snapshot{
		LoadAISettings: func() (*AISettings, error) { return &settings, nil },
		SaveAISettings: save,
	})
}

func TestAISettingsCRUDProvidersModelsRoles(t *testing.T) {
	ctx := context.Background()
	saved := AISettings{}
	v := settingsTestViewer(AISettings{
		Providers: []AIProviderConfig{{
			ID: "cloud", Name: "Cloud", API: "openai", BaseURL: "https://cloud.example/v1",
			APIKey: "env:CLOUD_KEY", Models: []string{"small"}, ModelAPIs: map[string]string{},
		}},
		Roles: []AIRoleConfig{{ID: "assistant", Name: "Assistant", Provider: "cloud", Model: "small"}},
	}, func(_ context.Context, settings AISettings) error {
		saved = settings
		return nil
	})
	if !v.openAISettings() {
		t.Fatal("AI settings did not open")
	}
	if v.aiSettings.selectedProvider != 0 || len(v.aiSettings.providers) != 1 {
		t.Fatalf("initial settings = %#v", v.aiSettings)
	}

	// Add a provider through the form (fields default to a valid provider).
	v.aiSettingsInput(ctx, tern.Key{Name: "a", Text: "a"})
	if v.aiSettings.form == nil || v.aiSettings.form.kind != "provider" {
		t.Fatal("provider form did not open")
	}
	if v.focusRequest == nil || *v.focusRequest != "layer.ai-form.field-0" {
		t.Fatalf("provider form focus = %v", v.focusRequest)
	}
	if !v.aiSettingsInput(ctx, &tern.Edit{ID: "layer.ai-form.field-1", Len: 12, From: 0, To: 12, Text: "Local 😀", Cursor: 8}) {
		t.Fatal("provider name edit was ignored")
	}
	if got := v.aiSettings.form.fieldValue("name"); got != "Local 😀" {
		t.Fatalf("provider name = %q", got)
	}
	if !v.aiSettingsInput(ctx, tern.Key{Name: "ctrl+s"}) {
		t.Fatal("save form key was ignored")
	}
	if v.aiSettings.form != nil || len(v.aiSettings.providers) != 2 {
		t.Fatalf("providers after add = %#v form=%#v", v.aiSettings.providers, v.aiSettings.form)
	}

	// Switch to Models and add a model with an API override.
	v.aiSettingsInput(ctx, &tern.Select{ID: "layer.ai-settings.section", Item: "models"})
	if v.aiSettings.section != "models" {
		t.Fatalf("section = %q", v.aiSettings.section)
	}
	v.aiSettingsInput(ctx, tern.Key{Name: "a", Text: "a"})
	if v.aiSettings.form == nil || v.aiSettings.form.kind != "model" {
		t.Fatal("model form did not open")
	}
	providerID := "provider-1"
	if !v.aiSettingsInput(ctx, &tern.Change{ID: "layer.ai-form.field-0", Value: providerID}) {
		t.Fatal("provider select ignored")
	}
	modelLen := len([]rune(v.aiSettings.form.fieldValue("model")))
	if !v.aiSettingsInput(ctx, &tern.Edit{ID: "layer.ai-form.field-1", Len: modelLen, From: 0, To: modelLen, Text: "custom-model", Cursor: 12}) {
		t.Fatal("model edit ignored")
	}
	if !v.aiSettingsInput(ctx, &tern.Change{ID: "layer.ai-form.field-2", Value: "anthropic"}) {
		t.Fatal("model API override ignored")
	}
	if !v.aiSettingsInput(ctx, tern.Key{Name: "enter"}) {
		t.Fatal("model form did not save")
	}
	row, ok := v.aiSettings.selectedModelRow()
	if !ok || row.model != "custom-model" || row.api != "anthropic" {
		t.Fatalf("new model = %#v ok=%t", row, ok)
	}

	// Edit the assistant role's model and provider.
	v.aiSettingsInput(ctx, &tern.Select{ID: "layer.ai-settings.section", Item: "roles"})
	v.aiSettingsInput(ctx, tern.Key{Name: "enter"})
	if v.aiSettings.form == nil || v.aiSettings.form.kind != "role" {
		t.Fatal("role form did not open")
	}
	if !v.aiSettingsInput(ctx, &tern.Change{ID: "layer.ai-form.field-1", Value: providerID}) {
		t.Fatal("role provider change ignored")
	}
	if v.aiSettings.form.fieldValue("model") != "custom-model" {
		t.Fatalf("role model options did not follow provider: %q", v.aiSettings.form.fieldValue("model"))
	}
	if !v.aiSettingsInput(ctx, &tern.Edit{ID: "layer.ai-form.field-0", Len: len([]rune("Assistant")), From: 0, To: 9, Text: "Main", Cursor: 4}) {
		t.Fatal("role name edit ignored")
	}
	if !v.aiSettingsInput(ctx, tern.Key{Name: "ctrl+s"}) {
		t.Fatal("role save ignored")
	}
	if v.aiSettings.roles[0].Name != "Main" || v.aiSettings.roles[0].Provider != providerID || v.aiSettings.roles[0].Model != "custom-model" {
		t.Fatalf("assistant role = %#v", v.aiSettings.roles[0])
	}

	// Save and activate the whole configuration.
	if !v.aiSettingsInput(ctx, &tern.Action{ID: "layer.ai-settings.foot.save"}) {
		t.Fatal("settings save action ignored")
	}
	if v.aiSettings != nil {
		t.Fatal("settings overlay stayed open after save")
	}
	if len(saved.Providers) != 2 || len(saved.Roles) != 3 {
		t.Fatalf("saved = %#v", saved)
	}
	found := false
	for _, provider := range saved.Providers {
		if provider.ID == providerID && provider.ModelAPIs["custom-model"] == "anthropic" {
			found = true
		}
	}
	if !found {
		t.Fatalf("saved providers = %#v", saved.Providers)
	}
}

func TestAISettingsBlocksDeletesInUseAndConfirmsRoles(t *testing.T) {
	ctx := context.Background()
	v := settingsTestViewer(AISettings{
		Providers: []AIProviderConfig{{
			ID: "cloud", Name: "Cloud", API: "openai", BaseURL: "https://cloud.example/v1",
			APIKey: "env:KEY", Models: []string{"small"}, ModelAPIs: map[string]string{},
		}},
		Roles: []AIRoleConfig{
			{ID: "assistant", Name: "Assistant", Provider: "cloud", Model: "small"},
			{ID: "oracle", Name: "Oracle", Provider: "cloud", Model: "small"},
		},
	}, func(context.Context, AISettings) error { return nil })
	v.openAISettings()
	if !v.aiSettingsInput(ctx, &tern.Action{ID: "layer.ai-settings.providers", Act: "delete", Item: "provider-0"}) {
		t.Fatal("delete action ignored")
	}
	if v.aiSettings.confirm != nil || v.aiSettings.err == "" {
		t.Fatalf("in-use provider delete: confirm=%#v err=%q", v.aiSettings.confirm, v.aiSettings.err)
	}
	v.aiSettingsInput(ctx, &tern.Select{ID: "layer.ai-settings.section", Item: "models"})
	if !v.aiSettingsInput(ctx, &tern.Action{ID: "layer.ai-settings.models", Act: "delete", Item: "model-0"}) {
		t.Fatal("model delete action ignored")
	}
	if v.aiSettings.confirm != nil || v.aiSettings.err == "" {
		t.Fatalf("in-use model delete: confirm=%#v err=%q", v.aiSettings.confirm, v.aiSettings.err)
	}
	v.aiSettingsInput(ctx, &tern.Select{ID: "layer.ai-settings.section", Item: "roles"})
	v.aiSettings.selectedRole = 0
	if !v.aiSettingsInput(ctx, &tern.Action{ID: "layer.ai-settings.roles", Act: "delete", Item: "role-0"}) {
		t.Fatal("assistant delete action ignored")
	}
	if v.aiSettings.confirm != nil || v.aiSettings.err == "" {
		t.Fatal("assistant delete was not refused")
	}
	v.aiSettings.selectedRole = 1
	if !v.aiSettingsInput(ctx, &tern.Action{ID: "layer.ai-settings.roles", Act: "delete", Item: "role-1"}) || v.aiSettings.confirm == nil {
		t.Fatal("oracle delete did not ask for confirmation")
	}
	generation := v.aiSettings.generation
	stale := &tern.Action{ID: "layer.ai-delete-confirm-999.foot.accept"}
	if v.aiSettingsInput(ctx, stale) {
		t.Fatal("stale confirmation accepted")
	}
	if !v.aiSettingsInput(ctx, &tern.Action{ID: "layer.ai-delete-confirm-" + itoa(generation) + ".foot.accept"}) {
		t.Fatal("confirmation accept ignored")
	}
	if v.aiSettings.confirm != nil || v.aiSettings.roles[1].Provider != "" {
		t.Fatalf("oracle after delete = %#v", v.aiSettings.roles[1])
	}
}

func itoa(value uint64) string {
	const digits = "0123456789"
	if value == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for value > 0 {
		i--
		buf[i] = digits[value%10]
		value /= 10
	}
	return string(buf[i:])
}

func TestAISettingsSecretMaskingAndReveal(t *testing.T) {
	ctx := context.Background()
	v := settingsTestViewer(AISettings{
		Providers: []AIProviderConfig{{
			ID: "cloud", Name: "Cloud", API: "openai", BaseURL: "https://cloud.example/v1",
			APIKey: "secret", Models: []string{"small"}, ModelAPIs: map[string]string{},
		}},
		Roles: []AIRoleConfig{{ID: "assistant", Name: "Assistant", Provider: "cloud", Model: "small"}},
	}, func(context.Context, AISettings) error { return nil })
	v.openAISettings()
	v.aiSettingsInput(ctx, tern.Key{Name: "enter"})
	if v.aiSettings.form == nil || v.aiSettings.form.kind != "provider" {
		t.Fatal("provider form did not open")
	}
	// Move to the secret field and append through its masked display length.
	v.aiSettings.form.focus = 4
	v.focusAIFormField(v.aiSettings.form)
	overlay, ok := v.aiSettingsOverlay().(ui.Overlay)
	if !ok {
		t.Fatal("form overlay has the wrong type")
	}
	var secret ui.Input
	var visit func(tern.Nodes)
	visit = func(nodes tern.Nodes) {
		for _, node := range nodes {
			switch n := node.(type) {
			case ui.Input:
				if n.Key == "field-4" {
					secret = n
				}
			case ui.Row:
				visit(n.Children)
			}
		}
	}
	visit(overlay.Children)
	if secret.Key == "" || secret.Text != "••••••" {
		t.Fatalf("secret input = %#v", secret)
	}
	if !v.aiSettingsInput(ctx, &tern.Edit{ID: "layer.ai-form.field-4", Len: 6, From: 6, To: 6, Text: "!", Cursor: 7}) {
		t.Fatal("masked secret edit ignored")
	}
	if got := v.aiSettings.form.fieldValue("api_key"); got != "secret!" {
		t.Fatalf("secret value = %q", got)
	}
	if !v.aiSettingsInput(ctx, &tern.Action{ID: "layer.ai-form.reveal-4"}) {
		t.Fatal("reveal toggle ignored")
	}
	overlay, _ = v.aiSettingsOverlay().(ui.Overlay)
	visit = func(nodes tern.Nodes) {
		for _, node := range nodes {
			switch n := node.(type) {
			case ui.Input:
				if n.Key == "field-4" && n.Text != "secret!" {
					t.Fatalf("revealed secret = %q", n.Text)
				}
			case ui.Row:
				visit(n.Children)
			}
		}
	}
	visit(overlay.Children)
}

func TestAISettingsOverlayRoutesNativeInput(t *testing.T) {
	ctx := context.Background()
	v := settingsTestViewer(AISettings{
		Providers: []AIProviderConfig{{ID: "cloud", Name: "Cloud", API: "openai", BaseURL: "https://cloud.example/v1", APIKey: "env:KEY", Models: []string{"small"}}},
		Roles:     []AIRoleConfig{{ID: "assistant", Name: "Assistant", Provider: "cloud", Model: "small"}},
	}, func(context.Context, AISettings) error { return nil })
	v.openAISettings()
	if changed, _ := v.input(ctx, nil, &tern.Action{ID: "layer.ai-settings.actions.add"}); !changed {
		t.Fatal("add action did not route")
	}
	if v.aiSettings.form == nil || v.aiSettings.form.kind != "provider" {
		t.Fatal("provider form did not open through input")
	}
	if v.focusRequest == nil || *v.focusRequest != "layer.ai-form.field-0" {
		t.Fatalf("focus request = %v", v.focusRequest)
	}
	if changed, _ := v.input(ctx, nil, tern.Key{Name: "tab"}); !changed {
		t.Fatal("tab did not route")
	}
	if v.aiSettings.form.focus != 1 || v.focusRequest == nil || *v.focusRequest != "layer.ai-form.field-1" {
		t.Fatalf("tab focus = %d request=%v", v.aiSettings.form.focus, v.focusRequest)
	}
	if changed, _ := v.input(ctx, nil, &tern.Edit{ID: "layer.ai-form.field-1", Len: 12, From: 0, To: 12, Text: "Mới 😀", Cursor: 6}); !changed {
		t.Fatal("native edit did not route")
	}
	if got := v.aiSettings.form.fieldValue("name"); got != "Mới 😀" {
		t.Fatalf("provider name = %q", got)
	}
}

func findAISettingsTable(t *testing.T, overlay ui.Overlay, key string) ui.Table {
	t.Helper()
	for _, child := range overlay.Children {
		if table, ok := child.(ui.Table); ok && table.Key == key {
			return table
		}
	}
	t.Fatalf("table %q not found in overlay", key)
	return ui.Table{}
}

func TestAISettingsTablesRenderAndRouteRows(t *testing.T) {
	ctx := context.Background()
	v := settingsTestViewer(AISettings{
		Providers: []AIProviderConfig{
			{ID: "local", Name: "Local", API: "openai-compatible", BaseURL: "http://localhost:11434/v1", APIKey: "literal-key", Models: []string{"tiny"}},
			{ID: "cloud", Name: "Cloud", API: "openai", BaseURL: "https://cloud.example/v1", APIKey: "env:CLOUD_KEY", Models: []string{"small", "large"}, ModelAPIs: map[string]string{"large": "anthropic"}},
		},
		Roles: []AIRoleConfig{
			{ID: "assistant", Name: "Assistant", Provider: "cloud", Model: "small"},
			{ID: "oracle", Name: "Oracle", Provider: "cloud", Model: "large"},
		},
	}, func(context.Context, AISettings) error { return nil })
	v.openAISettings()
	overlay, ok := v.aiSettingsOverlay().(ui.Overlay)
	if !ok {
		t.Fatal("AI settings overlay has the wrong type")
	}
	providers := findAISettingsTable(t, overlay, "providers")
	if !providers.Selectable || providers.Selected != "provider-0" || len(providers.Rows) != 2 || len(providers.Cols) != 5 {
		t.Fatalf("providers table = %#v", providers)
	}
	if cell, ok := providers.Rows[1].Cells["edit"].(ui.ButtonCell); !ok || cell.Act != "edit" || len(cell.Keys) != 1 || cell.Keys[0] != "enter" {
		t.Fatalf("provider edit cell = %#v", providers.Rows[1].Cells["edit"])
	}
	if cell, ok := providers.Rows[1].Cells["actions"].(ui.ButtonCell); !ok || cell.Act != "delete" || len(cell.Keys) != 1 || cell.Keys[0] != "d" || cell.Disabled != (ui.Disabled{}) {
		t.Fatalf("provider delete cell = %#v", providers.Rows[1].Cells["actions"])
	}
	if providers.Rows[0].ID != "provider-0" || providers.Rows[1].ID != "provider-1" {
		t.Fatalf("provider row ids = %q, %q", providers.Rows[0].ID, providers.Rows[1].ID)
	}
	if rows := providers.Rows; rows[0].Cells["provider"].(ui.TextCell).Text.String() != "cloud" || rows[0].Title != "Cloud" || rows[0].Cells["base_url"].(ui.TextCell).Text.String() != "https://cloud.example/v1" {
		t.Fatalf("cloud row = %#v", rows[0])
	}
	if rows := providers.Rows; rows[1].Cells["api"].(ui.TextCell).Text.String() != "openai-compatible" {
		t.Fatalf("local provider = %#v", rows[1].Cells)
	}

	if !v.aiSettingsInput(ctx, &tern.Select{ID: "layer.ai-settings.providers", Item: "provider-1"}) {
		t.Fatal("provider row select ignored")
	}
	if v.aiSettings.selectedProvider != 1 {
		t.Fatalf("selected provider = %d", v.aiSettings.selectedProvider)
	}
	if !v.aiSettingsInput(ctx, &tern.Action{ID: "layer.ai-settings.providers", Act: "delete", Item: "provider-1"}) {
		t.Fatal("provider row delete ignored")
	}
	if v.aiSettings.selectedProvider != 1 || v.aiSettings.confirm == nil || v.aiSettings.confirm.kind != "provider" {
		t.Fatalf("provider row delete confirm = %#v selected=%d", v.aiSettings.confirm, v.aiSettings.selectedProvider)
	}
	v.aiSettings.confirm = nil
	if !v.aiSettingsInput(ctx, &tern.Action{ID: "layer.ai-settings.providers", Act: "delete", Item: "provider-0"}) {
		t.Fatal("in-use provider row delete ignored")
	}
	if v.aiSettings.confirm != nil || v.aiSettings.err == "" || v.aiSettings.selectedProvider != 0 {
		t.Fatalf("in-use provider row delete: confirm=%#v err=%q selected=%d", v.aiSettings.confirm, v.aiSettings.err, v.aiSettings.selectedProvider)
	}
	if !v.aiSettingsInput(ctx, &tern.Select{ID: "layer.ai-settings.providers", Item: "provider-1"}) {
		t.Fatal("provider row reselect ignored")
	}
	if v.aiSettings.selectedProvider != 1 {
		t.Fatalf("selected provider = %d", v.aiSettings.selectedProvider)
	}
	if v.aiSettingsInput(ctx, &tern.Select{ID: "layer.ai-settings.providers", Item: "provider-9"}) {
		t.Fatal("out-of-range provider row select accepted")
	}
	if !v.aiSettingsInput(ctx, &tern.Action{ID: "layer.ai-settings.providers", Act: "edit", Item: "provider-1"}) {
		t.Fatal("provider inline edit ignored")
	}
	if v.aiSettings.form == nil || v.aiSettings.form.kind != "provider" || v.aiSettings.form.fieldValue("id") != "local" {
		t.Fatalf("inline provider edit form = %#v", v.aiSettings.form)
	}
	v.aiSettingsInput(ctx, tern.Key{Name: "escape"})
	if !v.aiSettingsInput(ctx, &tern.Activate{ID: "layer.ai-settings.providers", Item: "provider-1"}) {
		t.Fatal("provider double-click ignored")
	}
	if v.aiSettings.form == nil || v.aiSettings.form.kind != "provider" || v.aiSettings.form.fieldValue("id") != "local" {
		t.Fatalf("activated provider form = %#v", v.aiSettings.form)
	}
	v.aiSettingsInput(ctx, tern.Key{Name: "escape"})

	v.aiSettingsInput(ctx, &tern.Select{ID: "layer.ai-settings.section", Item: "models"})
	overlay, _ = v.aiSettingsOverlay().(ui.Overlay)
	models := findAISettingsTable(t, overlay, "models")
	if models.Selected != "model-0" || len(models.Rows) != 3 || len(models.Cols) != 6 {
		t.Fatalf("models table = %#v", models)
	}
	if cell, ok := models.Rows[0].Cells["edit"].(ui.ButtonCell); !ok || cell.Act != "edit" || cell.Keys[0] != "enter" {
		t.Fatalf("model edit cell = %#v", models.Rows[0].Cells["edit"])
	}
	if cell, ok := models.Rows[0].Cells["actions"].(ui.ButtonCell); !ok || cell.Act != "delete" || cell.Keys[0] != "d" {
		t.Fatalf("model delete cell = %#v", models.Rows[0].Cells["actions"])
	}
	if models.Rows[0].Cells["source"].(ui.BadgeCell).Text != "default" || models.Rows[0].Cells["api"].(ui.TextCell).Text.String() != "openai" {
		t.Fatalf("default model row = %#v", models.Rows[0].Cells)
	}
	if models.Rows[1].Cells["source"].(ui.BadgeCell).Text != "override" || models.Rows[1].Cells["api"].(ui.TextCell).Text.String() != "anthropic" {
		t.Fatalf("override model row = %#v", models.Rows[1].Cells)
	}
	if !v.aiSettingsInput(ctx, &tern.Select{ID: "layer.ai-settings.models", Item: "model-2"}) || v.aiSettings.selectedModel != 2 {
		t.Fatalf("model row select: selected=%d", v.aiSettings.selectedModel)
	}
	if !v.aiSettingsInput(ctx, &tern.Activate{ID: "layer.ai-settings.models", Item: "model-2"}) {
		t.Fatal("model double-click ignored")
	}
	if v.aiSettings.form == nil || v.aiSettings.form.kind != "model" || v.aiSettings.form.fieldValue("provider") != "local" || v.aiSettings.form.fieldValue("model") != "tiny" {
		t.Fatalf("activated model form = %#v", v.aiSettings.form)
	}
	v.aiSettingsInput(ctx, tern.Key{Name: "escape"})

	v.aiSettingsInput(ctx, &tern.Select{ID: "layer.ai-settings.section", Item: "roles"})
	overlay, _ = v.aiSettingsOverlay().(ui.Overlay)
	roles := findAISettingsTable(t, overlay, "roles")
	if roles.Selected != "role-0" || len(roles.Rows) != 3 || len(roles.Cols) != 7 {
		t.Fatalf("roles table = %#v", roles)
	}
	if cell, ok := roles.Rows[0].Cells["edit"].(ui.ButtonCell); !ok || cell.Act != "edit" {
		t.Fatalf("assistant edit cell = %#v", roles.Rows[0].Cells["edit"])
	}
	if cell, ok := roles.Rows[0].Cells["actions"].(ui.ButtonCell); !ok || cell.Disabled == (ui.Disabled{}) {
		t.Fatalf("assistant delete cell = %#v", roles.Rows[0].Cells["actions"])
	}
	if cell, ok := roles.Rows[1].Cells["actions"].(ui.ButtonCell); !ok || cell.Disabled != (ui.Disabled{}) {
		t.Fatalf("oracle delete cell = %#v", roles.Rows[1].Cells["actions"])
	}
	if roles.Rows[0].Cells["status"].(ui.BadgeCell).Text != "configured" || roles.Rows[2].Cells["status"].(ui.BadgeCell).Text != "not configured" {
		t.Fatalf("role statuses = %#v / %#v", roles.Rows[0].Cells["status"], roles.Rows[2].Cells["status"])
	}
	if !v.aiSettingsInput(ctx, &tern.Select{ID: "layer.ai-settings.roles", Item: "role-1"}) || v.aiSettings.selectedRole != 1 {
		t.Fatalf("role row select: selected=%d", v.aiSettings.selectedRole)
	}
	if !v.aiSettingsInput(ctx, &tern.Action{ID: "layer.ai-settings.roles", Act: "delete", Item: "role-1"}) || v.aiSettings.confirm == nil || v.aiSettings.confirm.kind != "role" {
		t.Fatalf("role row delete confirm = %#v", v.aiSettings.confirm)
	}
	v.aiSettings.confirm = nil
	if v.aiSettingsInput(ctx, &tern.Action{ID: "layer.ai-settings.roles", Act: "delete", Item: "role-9"}) {
		t.Fatal("invalid role row delete accepted")
	}
	if !v.aiSettingsInput(ctx, &tern.Activate{ID: "layer.ai-settings.roles", Item: "role-1"}) {
		t.Fatal("role double-click ignored")
	}
	if v.aiSettings.form == nil || v.aiSettings.form.kind != "role" || v.aiSettings.form.meta != "oracle" {
		t.Fatalf("activated role form = %#v", v.aiSettings.form)
	}
}

func TestAISettingsSaveRequiresAssistant(t *testing.T) {
	ctx := context.Background()
	v := settingsTestViewer(AISettings{
		Providers: []AIProviderConfig{{ID: "cloud", Name: "Cloud", API: "openai", BaseURL: "https://cloud.example/v1", APIKey: "env:KEY", Models: []string{"small"}}},
	}, func(context.Context, AISettings) error { return nil })
	v.openAISettings()
	v.aiSettingsInput(ctx, &tern.Action{ID: "layer.ai-settings.foot.save"})
	if v.aiSettings == nil || v.aiSettings.err == "" {
		t.Fatal("missing assistant was not reported")
	}
}
