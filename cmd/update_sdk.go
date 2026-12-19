/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/hashicorp/go-version"
	clierrors "github.com/metaplay/cli/internal/errors"
	"github.com/metaplay/cli/internal/tui"
	"github.com/metaplay/cli/pkg/auth"
	"github.com/metaplay/cli/pkg/metaproj"
	"github.com/metaplay/cli/pkg/portalapi"
	"github.com/metaplay/cli/pkg/styles"
	"github.com/rs/zerolog/log"
	"github.com/spf13/cobra"
)

type updateSdkOpts struct {
	flagToVersion                string // Target SDK version (non-interactive mode)
	flagAutoAgreeContracts       bool   // Automatically accept all outstanding personal agreements.
	flagYes                      bool   // Skip confirmation prompts
	flagSkipPatch                bool   // Skip patch file generation
	flagRestorePrebuiltDashboard bool   // Restore MetaplaySDK/PrebuiltDashboard/ if it was removed
}

func init() {
	o := &updateSdkOpts{}

	cmd := &cobra.Command{
		Use:   "sdk",
		Short: "Update the Metaplay SDK to a newer version",
		Run:   runCommand(o),
		Long: renderLong(o, `
			Update the Metaplay SDK in your project to a newer version.

			This command reads the current SDK version from MetaplaySDK/version.yaml, or
			sdkVersion in metaplay-project.yaml for a project on the SDK's NuGet packages,
			fetches available versions from the Metaplay portal, and offers update options:
			- Latest minor version within your current major release (e.g., 34.1 -> 34.3)
			- Latest version in the next major release (e.g., 34.x -> 35.2)

			Experimental: If local modifications to SDK files are detected, a patch file
			(metaplay-sdk-modifications.patch) will be extracted before updating. You can
			re-apply the changes with 'patch -p1' or 'git apply --reject'. Some hunks may
			fail if there are conflicts with the new SDK version and will require manual
			resolution. This feature is experimental - please ensure you use version control
			(e.g., git) to have a backup of your SDK modifications.

			You may also use your own preferred way to preserve the changes. If so, use
			--skip-patch to disable patch file generation.

			You must be logged in to the Metaplay portal (use 'metaplay auth login').
		`),
		Example: renderExample(`
			# Interactive update - choose from available versions
			metaplay update sdk

			# Update to a specific version
			metaplay update sdk --to-version=35.2

			# Update to latest in a major version (e.g., latest 35.x)
			metaplay update sdk --to-version=35

			# Update non-interactively and accept all outstanding personal agreements
			metaplay update sdk --to-version=35 --auto-agree --yes

			# Skip patch file generation (when handling SDK modifications yourself)
			metaplay update sdk --skip-patch
		`),
	}

	flags := cmd.Flags()
	flags.StringVar(&o.flagToVersion, "to-version", "", "Target SDK version to update to (required in non-interactive mode)")
	flags.BoolVar(&o.flagAutoAgreeContracts, "auto-agree", false, autoAgreeHelp)
	flags.BoolVar(&o.flagYes, "yes", false, "Skip confirmation prompts")
	flags.BoolVar(&o.flagSkipPatch, "skip-patch", false, "Skip patch file generation for SDK modifications")
	flags.BoolVar(&o.flagRestorePrebuiltDashboard, "restore-prebuilt-dashboard", false, "Restore MetaplaySDK/PrebuiltDashboard/ if it was removed")

	updateCmd.AddCommand(cmd)
}

func (o *updateSdkOpts) Prepare(cmd *cobra.Command, args []string) error {
	// Validate non-interactive mode requirements
	if !tui.IsInteractiveMode() && o.flagToVersion == "" {
		return fmt.Errorf("in non-interactive mode, --to-version is required")
	}
	return nil
}

// downloadInstalledSdk fetches the original archive for modification detection.
// The caller removes the temporary file after comparison.
func (o *updateSdkOpts) downloadInstalledSdk(ctx context.Context, portalClient *portalapi.Client, currentVersion string) (string, error) {
	currentVersionInfo, err := portalClient.FindSdkVersionByVersionOrName(currentVersion)
	if err != nil {
		return "", clierrors.Wrap(err, "Failed to look up current SDK version in portal").
			WithSuggestion("Use --skip-patch to skip modification detection and proceed with the update")
	}
	if currentVersionInfo == nil {
		return "", clierrors.Newf("Could not find current SDK version '%s' in portal", currentVersion).
			WithSuggestion("Use --skip-patch to skip modification detection and proceed with the update")
	}

	// Comparing local files needs the installed release archive.
	if err := ensureSdkDownloadContractsAccepted(ctx, portalClient, o.flagAutoAgreeContracts); err != nil {
		return "", err
	}

	log.Info().Msgf("Preparing update...")
	sdkZipPath, err := portalClient.DownloadSdkByVersionID(os.TempDir(), currentVersionInfo.ID, nil)
	if err != nil {
		return "", clierrors.Wrap(err, "Failed to download current SDK for modification comparison").
			WithSuggestion("Use --skip-patch to skip modification detection and proceed with the update")
	}
	return sdkZipPath, nil
}

func (o *updateSdkOpts) Run(cmd *cobra.Command) error {
	ctx := cmd.Context()

	// Find and load project config
	projectDir, err := findProjectDirectory()
	if err != nil {
		return err
	}

	projectConfig, err := metaproj.LoadProjectConfigFile(projectDir)
	if err != nil {
		return fmt.Errorf("failed to load project config: %w", err)
	}
	printProjectLoadWarnings(projectConfig)

	// A project on the SDK's NuGet packages has no MetaplaySDK directory to replace.
	if projectConfig.SdkVersion != nil {
		return o.runForSdkPackages(ctx, projectDir, projectConfig.SdkVersion)
	}

	// Resolve SDK root directory
	sdkRootDir := filepath.Join(projectDir, projectConfig.SdkRootDir)
	sdkRootDirAbs, err := filepath.Abs(sdkRootDir)
	if err != nil {
		return fmt.Errorf("failed to resolve SDK path: %w", err)
	}

	// Check SDK directory exists
	if _, err := os.Stat(sdkRootDirAbs); os.IsNotExist(err) {
		return fmt.Errorf("MetaplaySDK directory not found at %s", sdkRootDirAbs)
	}

	// Load current SDK version
	versionMetadata, err := metaproj.LoadSdkVersionMetadata(sdkRootDirAbs)
	if err != nil {
		return fmt.Errorf("failed to read current SDK version: %w\n\nThis SDK version is not supported by the update command. Please update manually", err)
	}
	currentVersion := versionMetadata.SdkVersion

	// Display header
	log.Info().Msg("")
	log.Info().Msg(styles.RenderTitle("Update Metaplay SDK"))
	log.Info().Msg("")

	// Authenticate
	authProvider, err := auth.NewDefaultAuthProvider()
	if err != nil {
		return err
	}
	tokenSet, err := tui.RequireLoggedIn(ctx, authProvider)
	if err != nil {
		return err
	}

	// Resolve what to do with the PrebuiltDashboard.
	prebuiltDashboardPlan, err := o.resolvePrebuiltDashboardPlan(ctx, sdkRootDirAbs)
	if err != nil {
		return err
	}

	// Detect local SDK modifications (unless --skip-patch is set)
	portalClient := portalapi.NewClient(tokenSet)
	var modifications []ModifiedFile
	var patchContent string
	var modificationCheckDone bool

	if !o.flagSkipPatch {
		sdkZipPath, err := o.downloadInstalledSdk(ctx, portalClient, currentVersion.String())
		if err != nil {
			return err
		}
		defer func() { _ = os.Remove(sdkZipPath) }()

		result, err := DetectSdkModificationsWithPatch(sdkRootDirAbs, sdkZipPath, prebuiltDashboardPlan.modificationExcludedDirs)
		if err != nil {
			return clierrors.Wrap(err, "Failed to check for SDK modifications").
				WithSuggestion("Use --skip-patch to skip modification detection and proceed with the update")
		}
		modifications = result.Modifications
		patchContent = result.PatchContent
		modificationCheckDone = true
	}

	// Display current state
	log.Info().Msg("")
	log.Info().Msgf("Current SDK version:  %s", styles.RenderTechnical(currentVersion.String()))
	log.Info().Msgf("SDK location:         %s", styles.RenderTechnical(sdkRootDirAbs))
	if prebuiltDashboardPlan.status != "" {
		log.Info().Msgf("PrebuiltDashboard:    %s", prebuiltDashboardPlan.status)
	}
	if modificationCheckDone {
		if len(modifications) > 0 {
			log.Info().Msgf("Modifications to SDK: %s", styles.RenderWarning(fmt.Sprintf("%d file(s)", len(modifications))))
		} else {
			log.Info().Msgf("Modifications to SDK: %s", styles.RenderMuted("no changes detected"))
		}
	}
	log.Info().Msg("")

	// Show modified files and warn user before proceeding
	var patchPath string
	if len(modifications) > 0 {
		patchPath = filepath.Join(projectDir, "metaplay-sdk-modifications.patch")
		log.Info().Msg(styles.RenderTitle("SDK Modifications Detected"))
		log.Info().Msg("")
		log.Info().Msg(styles.RenderWarning("EXPERIMENTAL: Automatic change preservation is an experimental feature."))
		log.Info().Msg(styles.RenderWarning("Make sure you use version control (e.g., git) to have a backup for your SDK modifications!"))
		log.Info().Msg("")
		log.Info().Msgf("The following SDK changes were detected and will be saved to a patch file: %s.", styles.RenderTechnical(patchPath))
		log.Info().Msg("")
		printModifiedFilesList(modifications, 20)
		log.Info().Msg("")

		// Warn about binary files that cannot be included in the patch
		binaryFiles := binaryModifiedFiles(modifications)
		if len(binaryFiles) > 0 {
			log.Info().Msg(styles.RenderWarning("WARNING: Binary files cannot be included in the patch and WILL BE OVERWRITTEN!"))
			log.Info().Msg("         Back up these files if you want to keep your changes:")
			for _, m := range binaryFiles {
				log.Info().Msgf("           [%s] %s", m.ModType, m.RelativePath)
			}
			log.Info().Msg("")
		}

		log.Info().Msgf("After the update, you can re-apply the changes from the SDK directory with either:")
		log.Info().Msgf("  %s", styles.RenderPrompt("patch -p1 < "+patchPath))
		log.Info().Msg("or")
		log.Info().Msgf("  %s", styles.RenderPrompt("git apply --reject "+patchPath))
		log.Info().Msg("")
		log.Info().Msg("Tip: Use 'patch -p1 --dry-run < <patch>' first to preview what will be applied.")
		log.Info().Msg("")
		log.Info().Msg("Note: Some hunks may fail if there are conflicting changes in the new SDK.")
		log.Info().Msg("      Failed hunks are saved to .rej files for manual resolution.")
		log.Info().Msg("")
		log.Info().Msg(styles.RenderWarning("If you encounter any issues with handling the patch, please report them at https://github.com/metaplay/cli/issues"))
		log.Info().Msg("")

		// Ask for confirmation
		if tui.IsInteractiveMode() {
			confirmed, err := tui.DoConfirmQuestion(ctx, "Continue with update?")
			if err != nil {
				return err
			}
			if !confirmed {
				log.Info().Msg(styles.RenderMuted("Update canceled."))
				return nil
			}
		} else {
			if !o.flagYes {
				return fmt.Errorf("local SDK modifications detected; use --yes to proceed anyway")
			}
			log.Warn().Msg("Proceeding despite modifications (--yes specified)")
		}

		// Save patch file
		if patchContent != "" {
			if err := os.WriteFile(patchPath, []byte(patchContent), 0644); err != nil {
				log.Warn().Msgf("Could not save patch file: %v", err)
			}
		}
	}

	// Fetch available versions
	log.Info().Msg("Checking for available updates...")
	allVersions, err := portalClient.GetSdkVersions()
	if err != nil {
		return fmt.Errorf("failed to fetch SDK versions: %w", err)
	}

	// Filter to downloadable versions only
	var versions []portalapi.SdkVersionInfo
	for _, v := range allVersions {
		if v.Downloadable {
			versions = append(versions, v)
		}
	}

	// Select target version
	var targetVersion *portalapi.SdkVersionInfo
	if o.flagToVersion != "" {
		// Non-interactive: use specified version
		targetVersion, err = resolveTargetVersion(o.flagToVersion, versions, currentVersion)
		if err != nil {
			return err
		}
	} else {
		// Interactive: find update options and let user choose
		targetVersion, err = selectVersionInteractively(versions, currentVersion)
		if err != nil {
			return err
		}
		if targetVersion == nil {
			// No updates available, message already printed
			return nil
		}
	}

	// Confirm update (when no modifications were detected)
	if len(modifications) == 0 && !o.flagYes {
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

	if o.flagSkipPatch {
		if err := ensureSdkDownloadContractsAccepted(ctx, portalClient, o.flagAutoAgreeContracts); err != nil {
			return err
		}
	}

	// Validate the target SDK version is supported
	if err := parseAndValidateSdkVersion(targetVersion.Version); err != nil {
		return err
	}

	// Apply the update
	log.Info().Msg("")
	log.Info().Msg(styles.RenderTitle(fmt.Sprintf("Updating SDK to %s", styles.RenderTechnical(targetVersion.Version))))
	log.Info().Msg("")

	// Remove existing SDK directory (with retries for transient file locks)
	log.Info().Msgf("  Removing existing SDK at %s...", styles.RenderTechnical(sdkRootDirAbs))
	if err := removeDirectoryWithRetry(sdkRootDirAbs, 3, 2*time.Second); err != nil {
		return fmt.Errorf("failed to remove existing SDK directory: %w\n\nThis can happen if files are in use by another process (e.g., Unity, IDE, dashboard dev server). Close any applications using SDK files and try again", err)
	}

	// Download and extract new SDK
	log.Info().Msgf("  Downloading and extracting SDK %s...", styles.RenderTechnical(targetVersion.Version))
	parentDir := filepath.Dir(sdkRootDirAbs)
	if err := downloadAndExtractSdk(tokenSet, parentDir, targetVersion, prebuiltDashboardPlan.extractExcludedDirs); err != nil {
		return fmt.Errorf("failed to download and extract SDK: %w", err)
	}

	// Success message and release notes
	log.Info().Msg("")
	log.Info().Msg(styles.RenderSuccess(fmt.Sprintf("✅ SDK updated successfully to version %s!", targetVersion.Version)))
	printSdkReleaseNotes(targetVersion, currentVersion)
	return nil
}

// printSdkReleaseNotes points to the release notes of the SDK version updated to, and to its
// migration guide after a major version update.
func printSdkReleaseNotes(targetVersion *portalapi.SdkVersionInfo, currentVersion *version.Version) {
	// Check if this was a major version update
	targetParsed, _ := version.NewVersion(targetVersion.Version)
	isMajorUpdate := targetParsed != nil && targetParsed.Segments()[0] > currentVersion.Segments()[0]

	hasReleaseNotes := targetVersion.ReleaseNotesURL != nil && *targetVersion.ReleaseNotesURL != ""
	releaseNotesURL := "https://docs.metaplay.io/miscellaneous/sdk-updates/release-notes/"
	if hasReleaseNotes {
		releaseNotesURL = *targetVersion.ReleaseNotesURL
	}

	log.Info().Msg("")
	log.Info().Msgf("📖 Release notes: %s", releaseNotesURL)

	if isMajorUpdate {
		log.Info().Msg("")
		log.Info().Msg(styles.RenderPrompt("This is a major release update. Follow the migration guide in the release notes!"))
	}
}

// What the SDK update does with MetaplaySDK/PrebuiltDashboard/.
type prebuiltDashboardPlan struct {
	modificationExcludedDirs []string // Excluded from modification detection
	extractExcludedDirs      []string // Excluded from extraction
	status                   string   // Rendered summary line, or empty when updated normally
}

// Resolves what to do with MetaplaySDK/PrebuiltDashboard/. A missing PrebuiltDashboard/
// is restored only if the user opts in.
func (o *updateSdkOpts) resolvePrebuiltDashboardPlan(ctx context.Context, sdkRootDirAbs string) (prebuiltDashboardPlan, error) {
	// The pre-built LiveOps Dashboard that ships inside the SDK. Projects may remove the
	// PrebuiltDashboard from their SDK copy if they use their own Dashboard. In this case,
	// we don't update the Dashboard unless the user explicitly requests it.
	const prebuiltDashboardSdkPath = "MetaplaySDK/PrebuiltDashboard"
	update := prebuiltDashboardPlan{}
	restore := prebuiltDashboardPlan{
		modificationExcludedDirs: []string{prebuiltDashboardSdkPath},
		status:                   styles.RenderAttention("will be restored"),
	}
	skip := prebuiltDashboardPlan{
		modificationExcludedDirs: []string{prebuiltDashboardSdkPath},
		extractExcludedDirs:      []string{prebuiltDashboardSdkPath},
		status:                   styles.RenderMuted("will not be updated"),
	}

	// Dashboard exists. Update.
	prebuiltDashboardPath := filepath.Join(sdkRootDirAbs, "PrebuiltDashboard")
	_, err := os.Stat(prebuiltDashboardPath)
	if err == nil {
		return update, nil
	}
	if !os.IsNotExist(err) {
		return prebuiltDashboardPlan{}, clierrors.Wrapf(err, "Failed to check for %s", prebuiltDashboardPath)
	}

	// Restore requested via command line
	if o.flagRestorePrebuiltDashboard {
		return restore, nil
	}

	// Dashboard doesn't exist. Only update if the user opts in.
	if tui.IsInteractiveMode() && !o.flagYes {
		log.Info().Msgf("%s is missing. It was likely removed on purpose, so it will not be restored.", styles.RenderTechnical(prebuiltDashboardSdkPath+"/"))
		confirmed, err := tui.DoConfirmQuestionDefaultNo(ctx, "Restore it anyway?")
		if err != nil {
			return prebuiltDashboardPlan{}, err
		}
		if confirmed {
			return restore, nil
		}
		return skip, nil
	}

	log.Info().Msgf("%s is missing. It was likely removed on purpose, so it will not be restored. Use --restore-prebuilt-dashboard to override.", styles.RenderTechnical(prebuiltDashboardSdkPath+"/"))
	return skip, nil
}

// resolveTargetVersion resolves the --to-version flag to a specific SDK version.
// Supports both exact versions (e.g., "35.2") and major-only (e.g., "35" -> latest 35.x).
func resolveTargetVersion(toVersion string, versions []portalapi.SdkVersionInfo, currentVersion *version.Version) (*portalapi.SdkVersionInfo, error) {
	if portalapi.IsMajorVersionOnly(toVersion) {
		// Find latest version for this major
		targetVersion := findLatestForMajor(versions, toVersion)
		if targetVersion == nil {
			return nil, fmt.Errorf("no SDK version found for major version %s", toVersion)
		}

		// Validate it's newer than current
		targetParsed, _ := version.NewVersion(targetVersion.Version)
		if !targetParsed.GreaterThan(currentVersion) {
			return nil, fmt.Errorf("target version %s is not newer than current version %s", targetVersion.Version, currentVersion)
		}

		log.Info().Msgf("Resolved version %s to %s", styles.RenderTechnical(toVersion), styles.RenderTechnical(targetVersion.Version))
		return targetVersion, nil
	}

	// Exact version match (canonicalize input so "36.1" matches "36.1.0")
	canonicalVersion := portalapi.CanonicalizeSdkVersion(toVersion)
	for i := range versions {
		if versions[i].Version == canonicalVersion {
			targetParsed, err := version.NewVersion(versions[i].Version)
			if err != nil {
				return nil, fmt.Errorf("invalid target version: %w", err)
			}
			if !targetParsed.GreaterThan(currentVersion) {
				return nil, fmt.Errorf("target version %s is not newer than current version %s", versions[i].Version, currentVersion)
			}
			return &versions[i], nil
		}
	}

	return nil, fmt.Errorf("SDK version '%s' not found", toVersion)
}

// sdkVersionOption represents a selectable SDK update option.
type sdkVersionOption struct {
	version     *portalapi.SdkVersionInfo
	parsed      *version.Version
	label       string
	description string
}

// selectVersionInteractively finds available update options and lets the user choose.
func selectVersionInteractively(versions []portalapi.SdkVersionInfo, currentVersion *version.Version) (*portalapi.SdkVersionInfo, error) {
	currentMajor := currentVersion.Segments()[0]
	nextMajor := currentMajor + 1

	// Find the recommended versions (latest in current major, latest in next major)
	latestInCurrentMajor := findLatestMinorUpdate(versions, currentMajor, currentVersion)
	latestInNextMajor := findLatestInMajor(versions, nextMajor)

	// Build list of selectable options (current major + next major only)
	var options []sdkVersionOption
	var futureVersions []portalapi.SdkVersionInfo

	for i := range versions {
		v := &versions[i]
		parsed, err := version.NewVersion(v.Version)
		if err != nil {
			continue
		}

		vMajor := parsed.Segments()[0]

		// Skip versions not newer than current
		if !parsed.GreaterThan(currentVersion) {
			continue
		}

		// Categorize by major version
		if vMajor == currentMajor || vMajor == nextMajor {
			// Selectable: current major or next major
			desc := ""
			if latestInCurrentMajor != nil && v.ID == latestInCurrentMajor.ID {
				desc = "Recommended minor update"
			} else if latestInNextMajor != nil && v.ID == latestInNextMajor.ID {
				desc = "Recommended major update"
			}

			options = append(options, sdkVersionOption{
				version:     v,
				parsed:      parsed,
				label:       v.Version,
				description: desc,
			})
		} else if vMajor > nextMajor {
			// Future: requires skipping a major
			futureVersions = append(futureVersions, *v)
		}
	}

	// Sort options by version descending (newest first)
	sortVersionOptions(options)

	// Check if any updates available
	if len(options) == 0 {
		log.Info().Msg("")
		log.Info().Msg(styles.RenderSuccess(fmt.Sprintf("✅ Your SDK is already up to date (version %s)", currentVersion.String())))
		return nil, nil
	}

	// Show future versions note if any exist (before the interactive selection)
	if len(futureVersions) > 0 {
		// Sort future versions descending and get unique major versions
		sortVersionInfos(futureVersions)
		futureMajors := getUniqueMajorVersions(futureVersions)

		log.Info().Msg("")
		if len(futureMajors) == 1 {
			log.Info().Msgf(styles.RenderMuted("Note: Release %d is available but requires updating to Release %d first."), futureMajors[0], nextMajor)
		} else {
			log.Info().Msgf(styles.RenderMuted("Note: Releases %s are available but require updating to Release %d first."), formatMajorList(futureMajors), nextMajor)
		}
	}

	// Let user choose using arrow key navigation
	selected, err := tui.ChooseFromListDialog(
		"Choose SDK Version",
		options,
		func(opt *sdkVersionOption) (string, string) {
			return opt.label, opt.description
		},
	)
	if err != nil {
		return nil, err
	}

	log.Info().Msgf(" %s %s", styles.RenderSuccess("✓"), selected.version.Version)

	return selected.version, nil
}

// getUniqueMajorVersions returns a sorted slice of unique major version numbers.
func getUniqueMajorVersions(versions []portalapi.SdkVersionInfo) []int {
	seen := make(map[int]bool)
	var majors []int

	for _, v := range versions {
		parsed, err := version.NewVersion(v.Version)
		if err != nil {
			continue
		}
		major := parsed.Segments()[0]
		if !seen[major] {
			seen[major] = true
			majors = append(majors, major)
		}
	}

	// Sort ascending
	slices.Sort(majors)

	return majors
}

// formatMajorList formats a list of major versions as "36, 37, 38".
func formatMajorList(majors []int) string {
	strs := make([]string, len(majors))
	for i, m := range majors {
		strs[i] = fmt.Sprintf("%d", m)
	}
	return joinWithCommaAnd(strs)
}

// joinWithCommaAnd joins strings with commas and "and" for the last item.
func joinWithCommaAnd(items []string) string {
	if len(items) == 0 {
		return ""
	}
	if len(items) == 1 {
		return items[0]
	}
	if len(items) == 2 {
		return items[0] + " and " + items[1]
	}
	var result strings.Builder
	for i, item := range items {
		if i == len(items)-1 {
			result.WriteString("and " + item)
		} else {
			result.WriteString(item + ", ")
		}
	}
	return result.String()
}

// compareSdkVersionsDesc compares two SdkVersionInfo by version, descending.
func compareSdkVersionsDesc(a, b portalapi.SdkVersionInfo) int {
	va, errA := version.NewVersion(a.Version)
	vb, errB := version.NewVersion(b.Version)
	if errA != nil || errB != nil {
		return strings.Compare(b.Version, a.Version)
	}
	if va.GreaterThan(vb) {
		return -1
	}
	if vb.GreaterThan(va) {
		return 1
	}
	return 0
}

// sortVersionOptions sorts SDK version options by version descending (newest first).
func sortVersionOptions(options []sdkVersionOption) {
	slices.SortFunc(options, func(a, b sdkVersionOption) int {
		return compareSdkVersionsDesc(*a.version, *b.version)
	})
}

// sortVersionInfos sorts SDK version infos by version descending (newest first).
func sortVersionInfos(versions []portalapi.SdkVersionInfo) {
	slices.SortFunc(versions, compareSdkVersionsDesc)
}

// findLatestInMajor finds the latest version for a specific major version.
func findLatestInMajor(versions []portalapi.SdkVersionInfo, major int) *portalapi.SdkVersionInfo {
	var best *portalapi.SdkVersionInfo
	var bestParsed *version.Version

	for i := range versions {
		v := &versions[i]
		parsed, err := version.NewVersion(v.Version)
		if err != nil {
			continue
		}

		if parsed.Segments()[0] != major {
			continue
		}

		if best == nil || parsed.GreaterThan(bestParsed) {
			best = v
			bestParsed = parsed
		}
	}

	return best
}

// findLatestMinorUpdate finds the latest version within the same major version
// that is greater than the current version.
func findLatestMinorUpdate(versions []portalapi.SdkVersionInfo, currentMajor int, currentVersion *version.Version) *portalapi.SdkVersionInfo {
	var best *portalapi.SdkVersionInfo
	var bestParsed *version.Version

	for i := range versions {
		v := &versions[i]
		parsed, err := version.NewVersion(v.Version)
		if err != nil {
			continue
		}

		// Must be same major version
		if parsed.Segments()[0] != currentMajor {
			continue
		}

		// Must be greater than current
		if !parsed.GreaterThan(currentVersion) {
			continue
		}

		// Track the best (highest) version
		if best == nil || parsed.GreaterThan(bestParsed) {
			best = v
			bestParsed = parsed
		}
	}

	return best
}

// findLatestMajorUpdate finds the latest version in any major version higher than current.
func findLatestMajorUpdate(versions []portalapi.SdkVersionInfo, currentMajor int) *portalapi.SdkVersionInfo {
	var best *portalapi.SdkVersionInfo
	var bestParsed *version.Version

	for i := range versions {
		v := &versions[i]
		parsed, err := version.NewVersion(v.Version)
		if err != nil {
			continue
		}

		// Must be a higher major version
		if parsed.Segments()[0] <= currentMajor {
			continue
		}

		// Track the best (highest) version
		if best == nil || parsed.GreaterThan(bestParsed) {
			best = v
			bestParsed = parsed
		}
	}

	return best
}

// findLatestForMajor finds the latest version for a specific major version number.
func findLatestForMajor(versions []portalapi.SdkVersionInfo, majorStr string) *portalapi.SdkVersionInfo {
	var targetMajor int
	_, _ = fmt.Sscanf(majorStr, "%d", &targetMajor)

	var best *portalapi.SdkVersionInfo
	var bestParsed *version.Version

	for i := range versions {
		v := &versions[i]
		parsed, err := version.NewVersion(v.Version)
		if err != nil {
			continue
		}

		if parsed.Segments()[0] != targetMajor {
			continue
		}

		if best == nil || parsed.GreaterThan(bestParsed) {
			best = v
			bestParsed = parsed
		}
	}

	return best
}

// removeDirectoryWithRetry attempts to remove a directory, retrying on failure.
// This helps handle transient file locks on Windows.
func removeDirectoryWithRetry(path string, maxRetries int, delay time.Duration) error {
	var err error
	for attempt := 0; attempt <= maxRetries; attempt++ {
		err = os.RemoveAll(path)
		if err == nil {
			return nil
		}

		// If this was the last attempt, don't wait
		if attempt == maxRetries {
			break
		}

		// Wait before retrying
		log.Debug().Msgf("Failed to remove directory (attempt %d/%d), retrying in %v: %v", attempt+1, maxRetries+1, delay, err)
		time.Sleep(delay)
	}
	return err
}
