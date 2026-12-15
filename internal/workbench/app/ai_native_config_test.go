package app

import (
	"path/filepath"
	"testing"

	"github.com/l3aro/perk-workbench/internal/ai"
	"github.com/l3aro/perk-workbench/internal/workbench/ternview"
)

func TestSaveNativeAIProviderPersistsProviderAndAssistant(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	model := readyModel(t)
	path := filepath.Join(t.TempDir(), "ai.json")
	model.aiConfigPath = path
	err := model.saveNativeAIProvider(&ternview.AIProviderConfig{
		ID: "openai", Name: "OpenAI", API: "openai",
		BaseURL: "https://api.example/v1", APIKey: "env:OPENAI_API_KEY",
		Models: "gpt-4o-mini, gpt-4o", Model: "gpt-4o-mini",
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
	assistant, ok := config.Agents["assistant"]
	if !ok || assistant.Provider != "openai" || assistant.Model != "gpt-4o-mini" || assistant.SystemPrompt == "" {
		t.Fatalf("assistant = %#v", assistant)
	}
}

func TestSaveNativeAIProviderRejectsModelOutsideProvider(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	model := readyModel(t)
	model.aiConfigPath = filepath.Join(t.TempDir(), "ai.json")
	err := model.saveNativeAIProvider(&ternview.AIProviderConfig{
		ID: "openai", Name: "OpenAI", API: "openai",
		BaseURL: "https://api.example/v1", APIKey: "env:OPENAI_API_KEY",
		Models: "gpt-4o-mini", Model: "unknown-model",
	})
	if err == nil {
		t.Fatal("unknown model was accepted")
	}
}
