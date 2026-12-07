/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package metaproj

import (
	"fmt"
	"path/filepath"

	clierrors "github.com/metaplay/cli/internal/errors"
)

// Name of the shared (client) game config archive file.
const sharedGameConfigFileName = "SharedGameConfig.mpa"

// Validate the 'gameConfig' section of metaplay-project.yaml (if any). Only checks
// that the paths are well-formed: the archives are build output and may not exist yet.
func validateGameConfigConfig(config *GameConfigConfig) error {
	if config == nil {
		return nil
	}
	if config.SourceDir != "" {
		if err := validateProjectPath("gameConfig.sourceDir", config.SourceDir); err != nil {
			return err
		}
	}
	if config.StaticArchive != "" {
		if err := validateProjectPath("gameConfig.staticArchive", config.StaticArchive); err != nil {
			return err
		}
	}
	for ndx, sharedArchive := range config.SharedArchives {
		if err := validateProjectPath(fmt.Sprintf("gameConfig.sharedArchives[%d]", ndx), sharedArchive); err != nil {
			return err
		}
	}
	return nil
}

// GetGameConfigSourceDir returns the game config source directory from 'gameConfig.sourceDir',
// relative to the working directory. Errors if it is not configured.
func (project *MetaplayProject) GetGameConfigSourceDir() (string, error) {
	if project.Config.GameConfig == nil || project.Config.GameConfig.SourceDir == "" {
		return "", clierrors.New("Game config source directory is not configured").
			WithSuggestion("Set 'gameConfig.sourceDir' in metaplay-project.yaml, or pass --sources")
	}
	return filepath.Join(project.RelativeDir, project.Config.GameConfig.SourceDir), nil
}

// GetGameConfigStaticArchive returns the path of the static (server) game config archive,
// relative to the working directory. Defaults to '<backendDir>/Server/GameConfig/StaticGameConfig.mpa'.
func (project *MetaplayProject) GetGameConfigStaticArchive() string {
	if project.Config.GameConfig != nil && project.Config.GameConfig.StaticArchive != "" {
		return filepath.Join(project.RelativeDir, project.Config.GameConfig.StaticArchive)
	}
	return filepath.Join(project.GetServerDir(), "GameConfig", "StaticGameConfig.mpa")
}

// GetGameConfigSharedArchives returns the paths of the shared (client) game config archives,
// relative to the working directory. Defaults to the Unity project's
// 'Assets/StreamingAssets/SharedGameConfig.mpa' when 'unityProjectDir' is set, and errors
// otherwise.
func (project *MetaplayProject) GetGameConfigSharedArchives() ([]string, error) {
	if project.Config.GameConfig != nil && len(project.Config.GameConfig.SharedArchives) > 0 {
		paths := make([]string, len(project.Config.GameConfig.SharedArchives))
		for ndx, sharedArchive := range project.Config.GameConfig.SharedArchives {
			paths[ndx] = filepath.Join(project.RelativeDir, sharedArchive)
		}
		return paths, nil
	}
	if project.Config.UnityProjectDir != "" {
		return []string{filepath.Join(project.GetUnityProjectDir(), "Assets", "StreamingAssets", sharedGameConfigFileName)}, nil
	}
	return nil, clierrors.New("Shared game config archive location is not configured").
		WithSuggestion("Set 'gameConfig.sharedArchives' in metaplay-project.yaml, or pass --shared").
		WithDetails("The default location is only known for projects that set 'unityProjectDir'")
}
