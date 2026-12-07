/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"os"

	clierrors "github.com/metaplay/cli/internal/errors"
	"github.com/metaplay/cli/pkg/metaproj"
)

// readGameConfigArchive reads a game config archive file to upload.
func readGameConfigArchive(path string) ([]byte, error) {
	archive, err := os.ReadFile(path)
	if err != nil {
		return nil, clierrors.Wrapf(err, "Failed to read game config archive '%s'", path).
			WithSuggestion("Build the archive with 'metaplay gameconfig build', or give the path of an archive")
	}
	if len(archive) == 0 {
		return nil, clierrors.Newf("Game config archive '%s' is empty", path)
	}
	return archive, nil
}

// resolveGameConfigUploadFile returns the archive file to upload: fileArg if given, otherwise
// the project's static archive.
func resolveGameConfigUploadFile(project *metaproj.MetaplayProject, fileArg string) (string, error) {
	if fileArg != "" {
		return absGameConfigPath(fileArg)
	}
	if project == nil {
		return "", clierrors.NewUsageError("No game config archive given, and no metaplay-project.yaml found to find the default archive from").
			WithSuggestion("Give the path of the archive as FILE, or run the command in a Metaplay project")
	}
	return resolveGameConfigStaticArchive(project, "")
}
