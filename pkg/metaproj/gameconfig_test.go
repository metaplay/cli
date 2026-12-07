/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package metaproj

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func newGameConfigTestProject(t *testing.T, yamlText string) *MetaplayProject {
	t.Helper()
	var config ProjectConfig
	if err := yaml.Unmarshal([]byte(yamlText), &config); err != nil {
		t.Fatalf("failed to parse project config: %v", err)
	}
	project, err := NewMetaplayProject(filepath.Join("some", "project"), &config)
	if err != nil {
		t.Fatalf("failed to create project: %v", err)
	}
	return project
}

func TestGameConfigConfig_ParsesYAML(t *testing.T) {
	project := newGameConfigTestProject(t, `
backendDir: Backend
gameConfig:
  sourceDir: GameConfigSource
  staticArchive: Backend/Server/GameConfig/StaticGameConfig.mpa
  sharedArchives:
    - WebClient/wwwroot/Assets/SharedGameConfig.mpa
    - Client/Assets/StreamingAssets/SharedGameConfig.mpa
`)
	want := &GameConfigConfig{
		SourceDir:     "GameConfigSource",
		StaticArchive: "Backend/Server/GameConfig/StaticGameConfig.mpa",
		SharedArchives: []string{
			"WebClient/wwwroot/Assets/SharedGameConfig.mpa",
			"Client/Assets/StreamingAssets/SharedGameConfig.mpa",
		},
	}
	if !reflect.DeepEqual(project.Config.GameConfig, want) {
		t.Errorf("got %+v, want %+v", project.Config.GameConfig, want)
	}
}

func TestGetGameConfigPaths_Configured(t *testing.T) {
	project := newGameConfigTestProject(t, `
backendDir: Backend
unityProjectDir: UnityClient
gameConfig:
  sourceDir: GameConfigSource
  staticArchive: Custom/Static.mpa
  sharedArchives:
    - WebClient/wwwroot/Assets/SharedGameConfig.mpa
`)
	root := filepath.Join("some", "project")

	sourceDir, err := project.GetGameConfigSourceDir()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if want := filepath.Join(root, "GameConfigSource"); sourceDir != want {
		t.Errorf("source dir: got %q, want %q", sourceDir, want)
	}

	if got, want := project.GetGameConfigStaticArchive(), filepath.Join(root, "Custom", "Static.mpa"); got != want {
		t.Errorf("static archive: got %q, want %q", got, want)
	}

	// Configured shared archives win over the Unity project default.
	shared, err := project.GetGameConfigSharedArchives()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := []string{filepath.Join(root, "WebClient", "wwwroot", "Assets", "SharedGameConfig.mpa")}
	if !reflect.DeepEqual(shared, want) {
		t.Errorf("shared archives: got %v, want %v", shared, want)
	}
}

func TestGetGameConfigPaths_Defaults(t *testing.T) {
	project := newGameConfigTestProject(t, `
backendDir: Backend
unityProjectDir: UnityClient
`)
	root := filepath.Join("some", "project")

	if _, err := project.GetGameConfigSourceDir(); err == nil || !strings.Contains(err.Error(), "not configured") {
		t.Errorf("source dir: expected 'not configured' error, got %v", err)
	}

	if got, want := project.GetGameConfigStaticArchive(), filepath.Join(root, "Backend", "Server", "GameConfig", "StaticGameConfig.mpa"); got != want {
		t.Errorf("static archive: got %q, want %q", got, want)
	}

	shared, err := project.GetGameConfigSharedArchives()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := []string{filepath.Join(root, "UnityClient", "Assets", "StreamingAssets", "SharedGameConfig.mpa")}
	if !reflect.DeepEqual(shared, want) {
		t.Errorf("shared archives: got %v, want %v", shared, want)
	}
}

func TestGetGameConfigSharedArchives_NoDefaultWithoutUnityProject(t *testing.T) {
	project := newGameConfigTestProject(t, `
backendDir: Backend
gameConfig:
  sourceDir: GameConfigSource
`)
	_, err := project.GetGameConfigSharedArchives()
	if err == nil {
		t.Fatal("expected an error, got nil")
	}
	if !strings.Contains(err.Error(), "not configured") {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestValidateGameConfigConfig(t *testing.T) {
	absPath := filepath.Join(t.TempDir(), "Static.mpa")
	tests := []struct {
		name    string
		config  *GameConfigConfig
		wantErr string
	}{
		{"nil", nil, ""},
		{"empty", &GameConfigConfig{}, ""},
		{"relative paths", &GameConfigConfig{SourceDir: "Src", StaticArchive: "a/Static.mpa", SharedArchives: []string{"b/Shared.mpa"}}, ""},
		{"absolute source dir", &GameConfigConfig{SourceDir: t.TempDir()}, "gameConfig.sourceDir"},
		{"absolute static archive", &GameConfigConfig{StaticArchive: absPath}, "gameConfig.staticArchive"},
		{"absolute shared archive", &GameConfigConfig{SharedArchives: []string{"ok.mpa", absPath}}, "gameConfig.sharedArchives[1]"},
		{"empty shared archive", &GameConfigConfig{SharedArchives: []string{""}}, "gameConfig.sharedArchives[0]"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := validateGameConfigConfig(test.config)
			if test.wantErr == "" {
				if err != nil {
					t.Errorf("unexpected error: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), test.wantErr) {
				t.Errorf("expected error mentioning %q, got %v", test.wantErr, err)
			}
		})
	}
}
