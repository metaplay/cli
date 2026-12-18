/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/hashicorp/go-version"
	"github.com/metaplay/cli/pkg/metaproj"
	"github.com/metaplay/cli/pkg/portalapi"
)

// The NuGet feeds of the SDK's packages, by their package base address (the flat container): the
// SDK's public versions are on nuget.org, and the pre-releases that the portal shows only to
// Metaplay and chosen users are on NuGet's test gallery.
var (
	nugetOrgPackagesURL  = "https://api.nuget.org/v3-flatcontainer"
	nugetTestPackagesURL = "https://apiint.nugettest.org/v3-flatcontainer"
)

// The service index of NuGet's test gallery, for a project's nuget.config.
const nugetTestServiceIndex = "https://apiint.nugettest.org/v3/index.json"

// The SDK's packages, which are always published together.
var sdkPackageIDs = []string{"Metaplay.Core", "Metaplay.Cloud", "Metaplay.Server", "Metaplay.BotClient", "Metaplay.Client"}

var nugetFeedClient = &http.Client{Timeout: 60 * time.Second}

// sdkPackagesFeed returns the package base address of the feed of an SDK version's packages, and
// the feed's name.
func sdkPackagesFeed(sdkVersion *portalapi.SdkVersionInfo) (string, string) {
	if sdkVersion.IsPublic {
		return nugetOrgPackagesURL, "nuget.org"
	}
	return nugetTestPackagesURL, "int.nugettest.org"
}

// latestSdkPackagesVersion returns the version of the latest publish of an SDK release's packages
// on the feed that has each of them, or nil if there is none. nuget.org has a release's packages
// at X.Y.Z only. NuGet's test gallery gets them again each time the release's tag moves before the
// release is public, at X.Y.Z.R for the later pushes, and a push that failed part way is pushed
// again with the next revision R.
func latestSdkPackagesVersion(ctx context.Context, feedURL string, release *version.Version) (*version.Version, error) {
	var common map[int64]*version.Version // by revision
	for _, id := range sdkPackageIDs {
		versions, err := nugetPackageVersions(ctx, feedURL, id)
		if err != nil {
			return nil, err
		}
		revisions := map[int64]*version.Version{}
		for _, s := range versions {
			v, err := version.NewVersion(s)
			if err != nil || len(v.Segments64()) > 4 || v.Metadata() != "" || !metaproj.SdkReleaseOfPackages(v).Equal(release) {
				continue
			}
			revision := int64(0)
			if segments := v.Segments64(); len(segments) == 4 {
				revision = segments[3]
			}
			if common == nil || common[revision] != nil {
				revisions[revision] = v
			}
		}
		common = revisions
	}
	var latest *version.Version
	for _, v := range common {
		if latest == nil || v.GreaterThan(latest) {
			latest = v
		}
	}
	return latest, nil
}

// nugetPackageVersions returns the versions of a package on the feed at feedURL, a package base
// address, or none if the feed doesn't have the package.
func nugetPackageVersions(ctx context.Context, feedURL, id string) ([]string, error) {
	url := fmt.Sprintf("%s/%s/index.json", strings.TrimSuffix(feedURL, "/"), strings.ToLower(id))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := nugetFeedClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("failed to list the versions of %s: %w", id, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusNotFound {
		return nil, nil
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("failed to list the versions of %s: %s returned %s", id, url, resp.Status)
	}
	var index struct {
		Versions []string `json:"versions"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&index); err != nil {
		return nil, fmt.Errorf("failed to read the versions of %s from %s: %w", id, url, err)
	}
	return index.Versions, nil
}
