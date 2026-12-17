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

	clierrors "github.com/metaplay/cli/internal/errors"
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
// metaplay-project.yaml and MetaplaySDKVersion in Directory.Build.props to the latest publish of the
// new release's packages, and the project's next build restores them. A newer publish of the
// project's own release is an update too.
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

	// The portal knows the SDK's releases, and the feeds the publishes of their packages.
	currentRelease := metaproj.SdkReleaseOfPackages(currentVersion)
	log.Info().Msgf("Current SDK version:  %s", styles.RenderTechnical(currentRelease.String()))
	log.Info().Msgf("SDK location:         %s", styles.RenderTechnical("NuGet packages "+currentVersion.Original()))
	log.Info().Msg("")

	log.Info().Msg("Checking for available updates...")
	allVersions, err := portalClient.GetSdkVersions()
	if err != nil {
		return fmt.Errorf("failed to fetch SDK versions: %w", err)
	}
	var versions []portalapi.SdkVersionInfo
	var currentInfo *portalapi.SdkVersionInfo
	hasNewerRelease := false
	for _, v := range allVersions {
		if !v.Downloadable {
			continue
		}
		versions = append(versions, v)
		if parsed, err := version.NewVersion(v.Version); err == nil {
			hasNewerRelease = hasNewerRelease || parsed.GreaterThan(currentRelease)
		}
	}
	for i := range versions {
		if parsed, err := version.NewVersion(versions[i].Version); err == nil && parsed.Equal(currentRelease) {
			currentInfo = &versions[i]
		}
	}

	// A newer publish of the current release's packages
	var currentLatest *version.Version
	if currentInfo != nil {
		feedURL, _ := sdkPackagesFeed(currentInfo)
		currentLatest, err = latestSdkPackagesVersion(ctx, feedURL, currentRelease)
		if err != nil {
			return err
		}
	}
	hasNewerPublish := currentLatest != nil && currentLatest.GreaterThan(currentVersion)

	var targetVersion *portalapi.SdkVersionInfo
	if o.flagToVersion != "" {
		if currentInfo != nil && portalapi.CanonicalizeSdkVersion(o.flagToVersion) == currentInfo.Version {
			targetVersion = currentInfo
		} else {
			targetVersion, err = resolveTargetVersion(o.flagToVersion, versions, currentRelease)
			if err != nil {
				return err
			}
		}
	} else if hasNewerRelease {
		if hasNewerPublish {
			log.Info().Msgf("The packages of SDK %s have a newer publish, %s: 'metaplay update sdk --to-version %s' updates to it.",
				currentRelease, currentLatest.Original(), currentRelease)
		}
		targetVersion, err = selectVersionInteractively(versions, currentRelease)
		if err != nil {
			return err
		}
		if targetVersion == nil {
			return nil
		}
	} else if hasNewerPublish {
		targetVersion = currentInfo
	} else {
		log.Info().Msg("")
		log.Info().Msg(styles.RenderSuccess(fmt.Sprintf("✅ Your SDK is already up to date (version %s, packages %s)", currentRelease, currentVersion.Original())))
		return nil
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

	// The latest publish of the target release's packages
	targetRelease, err := version.NewVersion(targetVersion.Version)
	if err != nil {
		return fmt.Errorf("invalid target version: %w", err)
	}
	feedURL, feedName := sdkPackagesFeed(targetVersion)
	packagesVersion := currentLatest
	if targetVersion != currentInfo {
		packagesVersion, err = latestSdkPackagesVersion(ctx, feedURL, targetRelease)
		if err != nil {
			return err
		}
	}
	if packagesVersion == nil {
		return clierrors.Newf("The packages of SDK %s are not all on %s", targetVersion.Version, feedName).
			WithSuggestion("Try again once the SDK's packages are published")
	}
	if !packagesVersion.GreaterThan(currentVersion) {
		log.Info().Msg("")
		log.Info().Msg(styles.RenderSuccess(fmt.Sprintf("✅ Your SDK is already up to date (version %s, packages %s)", currentRelease, currentVersion.Original())))
		return nil
	}
	newPackages := packagesVersion.Original()
	log.Info().Msgf("Packages of SDK %s:  %s (%s)", targetVersion.Version, styles.RenderTechnical(newPackages), feedName)
	if feedURL == nugetTestPackagesURL {
		log.Info().Msg(styles.RenderWarning(fmt.Sprintf("These packages are on NuGet's test gallery, int.nugettest.org: the project's nuget.config must list %s.", nugetTestServiceIndex)))
	}

	log.Info().Msg("")
	log.Info().Msg(styles.RenderTitle(fmt.Sprintf("Updating SDK to %s", styles.RenderTechnical(targetVersion.Version))))
	log.Info().Msg("")

	// The packages' version first: if metaplay-project.yaml were changed alone, the project's builds
	// would restore the old packages with the files of the new release.
	propsPath := filepath.Join(projectDir, "Directory.Build.props")
	propsUpdated, err := replaceInFile(propsPath, propsSdkVersionPattern, fmt.Sprintf("<MetaplaySDKVersion>%s</MetaplaySDKVersion>", newPackages))
	if err != nil {
		return err
	}
	if propsUpdated {
		log.Info().Msgf("  Set MetaplaySDKVersion in %s", styles.RenderTechnical(propsPath))
	}

	projectConfigPath := filepath.Join(projectDir, metaproj.ConfigFileName)
	if updated, err := replaceInFile(projectConfigPath, projectSdkVersionPattern, fmt.Sprintf(`sdkVersion: "%s"`, newPackages)); err != nil {
		return err
	} else if !updated {
		return fmt.Errorf("%s has no sdkVersion to update", projectConfigPath)
	}
	log.Info().Msgf("  Set sdkVersion in %s", styles.RenderTechnical(projectConfigPath))

	log.Info().Msg("")
	log.Info().Msg(styles.RenderSuccess(fmt.Sprintf("✅ SDK updated successfully to version %s, packages %s!", targetVersion.Version, newPackages)))
	if !propsUpdated {
		log.Info().Msg("")
		log.Info().Msg(styles.RenderWarning(fmt.Sprintf("%s sets no MetaplaySDKVersion: update the project's Metaplay packages to %s yourself, the version sdkVersion now names.", propsPath, newPackages)))
	}
	if targetVersion != currentInfo {
		printSdkReleaseNotes(targetVersion, currentRelease)
	}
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
