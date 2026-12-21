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

// The value of sdkVersion in metaplay-project.yaml, quoted or not, on a line of its own with an
// optional comment. A value with a YAML tag or anchor, such as '!!str 40.0.0', doesn't match.
var projectSdkVersionPattern = regexp.MustCompile(`(?m)^sdkVersion:[ \t]*("[^"\r\n]*"|'[^'\r\n]*'|[^\s#'"!&*][^\s#]*)[ \t]*(?:#[^\r\n]*)?\r?$`)

// The value of MetaplaySDKVersion in Directory.Build.props, the version of the project's Metaplay
// packages.
var propsSdkVersionPattern = regexp.MustCompile(`<MetaplaySDKVersion>([^<]*)</MetaplaySDKVersion>`)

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
		targetVersion, err = resolvePackagesTargetVersion(o.flagToVersion, versions, currentInfo, currentRelease)
		if err != nil {
			return err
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

	// Both files are checked before either is written, so that a failure leaves the project as it was.
	propsPath := filepath.Join(projectDir, "Directory.Build.props")
	propsContent, propsUpdated, err := replacedFileContent(propsPath, propsSdkVersionPattern, newPackages)
	if err != nil {
		return err
	}
	projectConfigPath := filepath.Join(projectDir, metaproj.ConfigFileName)
	configContent, configUpdated, err := replacedFileContent(projectConfigPath, projectSdkVersionPattern, fmt.Sprintf(`"%s"`, newPackages))
	if err != nil {
		return err
	}
	if !configUpdated {
		return clierrors.Newf("%s has no sdkVersion that the CLI can update", projectConfigPath).
			WithSuggestion(fmt.Sprintf("Write it on a line of its own, such as 'sdkVersion: \"%s\"', and run the update again", currentVersion.Original()))
	}

	// The packages' version first: if metaplay-project.yaml were changed alone, the project's builds
	// would restore the old packages with the files of the new release.
	if propsUpdated {
		if err := writeFileContent(propsPath, propsContent); err != nil {
			return err
		}
		log.Info().Msgf("  Set MetaplaySDKVersion in %s", styles.RenderTechnical(propsPath))
	}
	if err := writeFileContent(projectConfigPath, configContent); err != nil {
		return err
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

// resolvePackagesTargetVersion resolves --to-version for a project on the SDK's NuGet packages. A
// version of the project's own release, or a major version whose latest release is the project's,
// names the current release, for a newer publish of its packages.
func resolvePackagesTargetVersion(toVersion string, versions []portalapi.SdkVersionInfo, currentInfo *portalapi.SdkVersionInfo, currentRelease *version.Version) (*portalapi.SdkVersionInfo, error) {
	if portalapi.IsMajorVersionOnly(toVersion) {
		if latest := findLatestForMajor(versions, toVersion); latest != nil {
			log.Info().Msgf("Resolved version %s to %s", styles.RenderTechnical(toVersion), styles.RenderTechnical(latest.Version))
			toVersion = latest.Version
		}
	}
	if currentInfo != nil && portalapi.CanonicalizeSdkVersion(toVersion) == currentInfo.Version {
		return currentInfo, nil
	}
	return resolveTargetVersion(toVersion, versions, currentRelease)
}

// replacedFileContent returns the content of the file at path with the first submatch of pattern,
// which must match once, replaced by value. It returns false if the file or the match is missing.
func replacedFileContent(path string, pattern *regexp.Regexp, value string) ([]byte, bool, error) {
	content, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("failed to read %s: %w", path, err)
	}
	matches := pattern.FindAllSubmatchIndex(content, -1)
	switch len(matches) {
	case 0:
		return nil, false, nil
	case 1:
	default:
		return nil, false, fmt.Errorf("%s has %d matches of %s, expected one", path, len(matches), pattern)
	}
	start, end := matches[0][2], matches[0][3]
	return append(append(append([]byte{}, content[:start]...), value...), content[end:]...), true, nil
}

// writeFileContent writes content to the existing file at path, keeping its permissions.
func writeFileContent(path string, content []byte) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if err := os.WriteFile(path, content, info.Mode().Perm()); err != nil {
		return fmt.Errorf("failed to write %s: %w", path, err)
	}
	return nil
}
