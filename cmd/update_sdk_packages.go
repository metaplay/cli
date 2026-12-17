/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"

	"github.com/hashicorp/go-version"
	"github.com/rs/zerolog/log"

	"github.com/metaplay/cli/internal/tui"
	"github.com/metaplay/cli/pkg/auth"
	"github.com/metaplay/cli/pkg/metaproj"
	"github.com/metaplay/cli/pkg/portalapi"
	"github.com/metaplay/cli/pkg/styles"
)

// The value of sdkVersion in metaplay-project.yaml, quoted or not.
var projectSdkVersionPattern = regexp.MustCompile(`(?m)^sdkVersion:[ \t]*("[^"\r\n]*"|'[^'\r\n]*'|[^\s#]+)`)

// MetaplaySDKVersion in Directory.Build.props, the version of the project's Metaplay packages.
var propsSdkVersionPattern = regexp.MustCompile(`<MetaplaySDKVersion>[^<]*</MetaplaySDKVersion>`)

// runForSdkPackages updates a project on the SDK's NuGet packages: it sets sdkVersion in
// metaplay-project.yaml and MetaplaySDKVersion in Directory.Build.props to the new version, and
// the project's next build restores the new packages.
func (o *updateSdkOpts) runForSdkPackages(ctx context.Context, projectDir string, currentVersion *version.Version) error {
	log.Info().Msg("")
	log.Info().Msg(styles.RenderTitle("Update Metaplay SDK"))
	log.Info().Msg("")

	authProvider, err := auth.NewDefaultAuthProvider()
	if err != nil {
		return err
	}
	tokenSet, err := tui.RequireLoggedIn(ctx, authProvider)
	if err != nil {
		return err
	}
	portalClient := portalapi.NewClient(tokenSet)

	log.Info().Msgf("Current SDK version:  %s", styles.RenderTechnical(currentVersion.String()))
	log.Info().Msgf("SDK location:         %s", styles.RenderTechnical("NuGet packages"))
	log.Info().Msg("")

	log.Info().Msg("Checking for available updates...")
	allVersions, err := portalClient.GetSdkVersions()
	if err != nil {
		return fmt.Errorf("failed to fetch SDK versions: %w", err)
	}
	var versions []portalapi.SdkVersionInfo
	for _, v := range allVersions {
		if v.Downloadable {
			versions = append(versions, v)
		}
	}

	var targetVersion *portalapi.SdkVersionInfo
	if o.flagToVersion != "" {
		targetVersion, err = resolveTargetVersion(o.flagToVersion, versions, currentVersion)
		if err != nil {
			return err
		}
	} else {
		targetVersion, err = selectVersionInteractively(versions, currentVersion)
		if err != nil {
			return err
		}
		if targetVersion == nil {
			return nil
		}
	}
	if err := parseAndValidateSdkVersion(targetVersion.Version); err != nil {
		return err
	}

	if !o.flagYes {
		if !tui.IsInteractiveMode() {
			return fmt.Errorf("confirmation required; use --yes to skip")
		}
		log.Info().Msg("")
		confirmed, err := tui.DoConfirmQuestion(ctx, "Proceed with SDK update?")
		if err != nil {
			return err
		}
		if !confirmed {
			log.Info().Msg(styles.RenderMuted("Update canceled."))
			return nil
		}
	}

	log.Info().Msg("")
	log.Info().Msg(styles.RenderTitle(fmt.Sprintf("Updating SDK to %s", styles.RenderTechnical(targetVersion.Version))))
	log.Info().Msg("")

	// The packages' version first: if metaplay-project.yaml were changed alone, the project's builds
	// would restore the old packages with the files of the new release.
	propsPath := filepath.Join(projectDir, "Directory.Build.props")
	propsUpdated, err := replaceInFile(propsPath, propsSdkVersionPattern, fmt.Sprintf("<MetaplaySDKVersion>%s</MetaplaySDKVersion>", targetVersion.Version))
	if err != nil {
		return err
	}
	if propsUpdated {
		log.Info().Msgf("  Set MetaplaySDKVersion in %s", styles.RenderTechnical(propsPath))
	}

	projectConfigPath := filepath.Join(projectDir, metaproj.ConfigFileName)
	if updated, err := replaceInFile(projectConfigPath, projectSdkVersionPattern, fmt.Sprintf(`sdkVersion: "%s"`, targetVersion.Version)); err != nil {
		return err
	} else if !updated {
		return fmt.Errorf("%s has no sdkVersion to update", projectConfigPath)
	}
	log.Info().Msgf("  Set sdkVersion in %s", styles.RenderTechnical(projectConfigPath))

	log.Info().Msg("")
	log.Info().Msg(styles.RenderSuccess(fmt.Sprintf("✅ SDK updated successfully to version %s!", targetVersion.Version)))
	if !propsUpdated {
		log.Info().Msg("")
		log.Info().Msg(styles.RenderWarning(fmt.Sprintf("%s sets no MetaplaySDKVersion: update the project's Metaplay packages to %s yourself, the version sdkVersion now names.", propsPath, targetVersion.Version)))
	}
	printSdkReleaseNotes(targetVersion, currentVersion)
	return nil
}

// replaceInFile replaces the one match of pattern in the file at path, and reports whether it
// found one. A missing file has no match.
func replaceInFile(path string, pattern *regexp.Regexp, replacement string) (bool, error) {
	content, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("failed to read %s: %w", path, err)
	}
	matches := pattern.FindAllIndex(content, -1)
	switch len(matches) {
	case 0:
		return false, nil
	case 1:
	default:
		return false, fmt.Errorf("%s has %d matches of %s, expected one", path, len(matches), pattern)
	}
	updated := append(append(append([]byte{}, content[:matches[0][0]]...), replacement...), content[matches[0][1]:]...)
	info, err := os.Stat(path)
	if err != nil {
		return false, err
	}
	if err := os.WriteFile(path, updated, info.Mode().Perm()); err != nil {
		return false, fmt.Errorf("failed to write %s: %w", path, err)
	}
	return true, nil
}
