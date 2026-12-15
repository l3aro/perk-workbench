package app

import (
	"path/filepath"
	"testing"

	"github.com/l3aro/perk-workbench/internal/ai"
	"github.com/l3aro/perk-workbench/internal/workbench/ternview"
)

func TestSaveNativeAISettingsPersistsThreeLayers(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	model := readyModel(t)
	path := filepath.Join(t.TempDir(), "ai.json")
	model.aiConfigPath = path
	if err := ai.Save(path, ai.Config{
		Providers: map[string]ai.Provider{"openai": {Name: "Old", API: ai.APIOpenAI, BaseURL: "https://api.example/v1", APIKey: "env:KEY", Models: []string{"gpt-4o-mini", "gpt-4o"}}},
		Agents:    map[string]ai.Agent{"custom": {Name: "Custom", Provider: "openai", Model: "gpt-4o", SystemPrompt: "keep"}},
	}); err != nil {
		t.Fatal(err)
	}
	err := model.saveNativeAISettings(&ternview.AISettings{
		Providers: []ternview.AIProviderConfig{{
			ID: "openai", Name: "OpenAI", API: "openai",
			BaseURL: "https://api.example/v1", APIKey: "env:OPENAI_API_KEY",
			Models:    []string{"gpt-4o-mini", "gpt-4o"},
			ModelAPIs: map[string]string{"gpt-4o": "openai-compatible"},
		}},
		Roles: []ternview.AIRoleConfig{
			{ID: "assistant", Name: "Assistant", Provider: "openai", Model: "gpt-4o-mini"},
			{ID: "oracle", Name: "Oracle", Provider: "openai", Model: "gpt-4o", SystemPrompt: "reason"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	config, err := ai.LoadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	provider, ok := config.Providers["openai"]
	if !ok || provider.Name != "OpenAI" || provider.BaseURL != "https://api.example/v1" || len(provider.Models) != 2 {
		t.Fatalf("provider = %#v", provider)
	}
	if provider.ModelAPIs["gpt-4o"] != ai.APIOpenAICompatible {
		t.Fatalf("model override = %#v", provider.ModelAPIs)
	}
	assistant, ok := config.Agents["assistant"]
	if !ok || assistant.Provider != "openai" || assistant.Model != "gpt-4o-mini" || assistant.SystemPrompt == "" {
		t.Fatalf("assistant = %#v", assistant)
	}
	oracle, ok := config.Agents["oracle"]
	if !ok || oracle.Model != "gpt-4o" || oracle.SystemPrompt != "reason" {
		t.Fatalf("oracle = %#v", oracle)
	}
	if _, ok := config.Agents["custom"]; !ok {
		t.Fatal("unmanaged agent was removed")
	}
}

func TestSaveNativeAISettingsRequiresAssistant(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	model := readyModel(t)
	path := filepath.Join(t.TempDir(), "ai.json")
	model.aiConfigPath = path
	err := model.saveNativeAISettings(&ternview.AISettings{
		Providers: []ternview.AIProviderConfig{{ID: "openai", Name: "OpenAI", API: "openai", BaseURL: "https://api.example/v1", APIKey: "env:KEY", Models: []string{"m"}}},
		Roles:     []ternview.AIRoleConfig{{ID: "oracle", Provider: "openai", Model: "m"}},
	})
	if err == nil {
		t.Fatal("configuration without assistant was accepted")
	}
}

func TestTernAISettingsFromConfigRoundTripsModelsAndRoles(t *testing.T) {
	settings := ternAISettingsFromConfig(ai.Config{
		Providers: map[string]ai.Provider{
			"cloud": {Name: "Cloud", API: ai.APIOpenAI, BaseURL: "https://api.example/v1", APIKey: "env:KEY", Models: []string{"m"}, ModelAPIs: map[string]ai.API{"m": ai.APIAnthropic}},
		},
		Agents: map[string]ai.Agent{
			"assistant": {Name: "Assistant", Provider: "cloud", Model: "m"},
		},
	})
	if len(settings.Providers) != 1 || settings.Providers[0].ModelAPIs["m"] != "anthropic" {
		t.Fatalf("providers = %#v", settings.Providers)
	}
	if len(settings.Roles) != 1 || settings.Roles[0].ID != "assistant" {
		t.Fatalf("roles = %#v", settings.Roles)
	}
}
