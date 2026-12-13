/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package portalapi

import (
	"archive/zip"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"

	kjson "sigs.k8s.io/json"

	"github.com/metaplay/cli/pkg/metahttp"
)

const sdkVersionsPath = "/api/cli/v1/sdk/versions"

func (c *Client) sdkMetadata(path string, target any) ([]byte, error) {
	resp, err := c.httpClient.Resty.R().Get(path)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode() != http.StatusOK {
		return nil, sdkResponseError(resp.StatusCode(), c.httpClient.BaseURL+path, resp.Body())
	}
	if err := kjson.UnmarshalCaseSensitivePreserveInts(resp.Body(), target); err != nil {
		return nil, fmt.Errorf("decode SDK metadata: %w", err)
	}
	return resp.Body(), nil
}

// GetLatestSdkVersionInfo returns the latest SDK release.
func (c *Client) GetLatestSdkVersionInfo() (*SdkVersionInfo, error) {
	var latest GetLatestSdkVersionResponse
	body, err := c.sdkMetadata(sdkVersionsPath+"/latest", &latest)
	if err != nil {
		return nil, fmt.Errorf("get latest SDK version: %w", err)
	}
	info, err := sdkVersionInfo(latest, body)
	if err != nil {
		return nil, err
	}
	return &info, nil
}

// GetSdkVersions returns all visible SDK versions in catalog order.
func (c *Client) GetSdkVersions() ([]SdkVersionInfo, error) {
	var catalog ListSdkVersionsResponse
	body, err := c.sdkMetadata(sdkVersionsPath, &catalog)
	if err != nil {
		return nil, fmt.Errorf("list SDK versions: %w", err)
	}
	if catalog.Versions == nil {
		return nil, fmt.Errorf("missing versions in SDK catalog")
	}
	var raw struct {
		Versions []json.RawMessage `json:"versions"`
	}
	if err := kjson.UnmarshalCaseSensitivePreserveInts(body, &raw); err != nil {
		return nil, err
	}
	versions := make([]SdkVersionInfo, len(catalog.Versions))
	for i, v := range catalog.Versions {
		versions[i], err = sdkVersionInfo(GetLatestSdkVersionResponse(v), raw.Versions[i])
		if err != nil {
			return nil, fmt.Errorf("versions[%d]: %w", i, err)
		}
	}
	return versions, nil
}

func sdkVersionInfo(v GetLatestSdkVersionResponse, raw []byte) (SdkVersionInfo, error) {
	// Generated values alone cannot distinguish absent fields from false,
	// empty strings, the zero UUID or explicit null for nullable properties.
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return SdkVersionInfo{}, err
	}
	for _, key := range []string{"versionId", "version", "name", "isPublic", "isTestAsset", "createdAt", "downloadable"} {
		if fields[key] == nil || string(fields[key]) == "null" {
			return SdkVersionInfo{}, fmt.Errorf("missing or null SDK field %s", key)
		}
	}
	for _, key := range []string{"description", "releaseDate", "releaseNotesUrl", "storagePath"} {
		if fields[key] == nil {
			return SdkVersionInfo{}, fmt.Errorf("missing SDK field %s", key)
		}
	}
	var id string
	if err := json.Unmarshal(fields["versionId"], &id); err != nil || !cliUUIDPattern.MatchString(id) {
		return SdkVersionInfo{}, fmt.Errorf("invalid SDK versionId")
	}
	return SdkVersionInfo{
		ID:              v.VersionId.String(),
		Version:         CanonicalizeSdkVersion(v.Version),
		Name:            v.Name,
		Description:     v.Description,
		IsPublic:        v.IsPublic,
		IsTestAsset:     v.IsTestAsset,
		ReleaseDate:     v.ReleaseDate,
		ReleaseNotesURL: v.ReleaseNotesUrl,
		StoragePath:     v.StoragePath,
		CreatedAt:       v.CreatedAt,
		Downloadable:    v.Downloadable,
	}, nil
}

// DownloadSdkByVersionID streams a selected SDK archive to a temporary file.
// The caller owns the returned path. Progress totals are zero if unknown.
func (c *Client) DownloadSdkByVersionID(targetDir, versionID string, onProgress func(downloaded, total int64)) (string, error) {
	if !cliUUIDPattern.MatchString(versionID) {
		return "", fmt.Errorf("invalid SDK version ID")
	}
	path := sdkVersionsPath + "/" + versionID + "/download"
	file, err := os.CreateTemp(targetDir, "metaplay-sdk-*.zip")
	if err != nil {
		return "", err
	}
	name := file.Name()
	success := false
	defer func() {
		if !success {
			_ = os.Remove(name)
		}
	}()
	if err := file.Close(); err != nil {
		return "", err
	}
	resp, err := metahttp.Download(c.httpClient, path, name, onProgress)
	if err != nil {
		return "", fmt.Errorf("failed to download SDK: %w", err)
	}
	if resp.StatusCode() != http.StatusOK {
		return "", sdkResponseError(resp.StatusCode(), c.httpClient.BaseURL+path, resp.Body())
	}
	archive, err := zip.OpenReader(name)
	if err != nil {
		return "", fmt.Errorf("invalid SDK archive: %w", err)
	}
	if err := archive.Close(); err != nil {
		return "", err
	}
	success = true
	return name, nil
}

func sdkResponseError(status int, endpoint string, body []byte) error {
	err := cliResponseError(status, endpoint, body)
	if apiErr, ok := errors.AsType[*CLIAPIError](err); ok {
		switch apiErr.Code {
		case "AGREEMENT_REQUIRED":
			return fmt.Errorf("accept the required agreements before downloading the SDK: %w", err)
		case "SDK_VERSION_NOT_FOUND":
			return fmt.Errorf("SDK version not found: %w", err)
		case "SDK_ARCHIVE_UNAVAILABLE":
			return fmt.Errorf("SDK version has no associated archive: %w", err)
		case "SDK_ARCHIVE_NOT_FOUND":
			return fmt.Errorf("SDK archive not found: %w", err)
		}
	}
	return err
}
