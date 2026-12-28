/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
)

// Cleaning removes every dist/ folder under the SDK frontend and the project dashboard, and nothing named dist/ elsewhere.
func TestCleanTemporaryDashboardFiles(t *testing.T) {
	root := t.TempDir()
	sdk := filepath.Join(root, "MetaplaySDK")
	dashboard := filepath.Join(root, "Backend", "Dashboard")
	path := func(name string) string { return filepath.Join(root, filepath.FromSlash(name)) }

	removed := []string{
		"node_modules/a/index.js",
		"MetaplaySDK/Frontend/Core/node_modules/a/index.js",
		"MetaplaySDK/Frontend/Core/dist/index.js",
		"MetaplaySDK/Frontend/Plugins/Nested/dist/index.js",
		"Backend/Dashboard/node_modules/a/index.js",
		"Backend/Dashboard/dist/index.html",
		"Backend/Dashboard/packages/nested/dist/index.js",
	}
	kept := []string{
		"MetaplaySDK/Scripts/MetaplayImxLinkSdkJsPlugin/dist/plugin.min.js",
		"MetaplaySDK/Frontend/Core/src/index.ts",
		"Assets/Plugins/dist/library.js",
		"Backend/Server/dist/data.json",
		"Backend/Dashboard/src/dist.ts",
		"Backend/Dashboard/scripts/dist",
		// Nested node_modules in the dashboard are left alone, so what is in them stays whole.
		"Backend/Dashboard/packages/nested/node_modules/a/dist/index.js",
		"Backend/Dashboard/.git/refs/heads/dist/topic",
		"linked-build/index.js",
		"linked-package/dist/index.js",
	}
	writeFiles(t, root, slices.Concat(removed, kept)...)
	// A dist/ that is a link is removed as a link, and a link to a folder that has a dist/ is not followed.
	removedLink := "MetaplaySDK/Frontend/Linked/dist"
	keptLink := "Backend/Dashboard/packages/linked"
	if runtime.GOOS != "windows" { // Creating symbolic links on Windows needs a privilege.
		if err := os.MkdirAll(filepath.Dir(path(removedLink)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(path("linked-build"), path(removedLink)); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(path("linked-package"), path(keptLink)); err != nil {
			t.Fatal(err)
		}
		removed = append(removed, removedLink)
		kept = append(kept, keptLink)
	}

	// The second run finds nothing to delete, which is not an error.
	for range 2 {
		if err := cleanTemporaryDashboardFiles(root, sdk, dashboard); err != nil {
			t.Fatal(err)
		}
		for _, name := range removed {
			if _, err := os.Lstat(path(name)); !os.IsNotExist(err) {
				t.Errorf("%s was not removed (err: %v)", name, err)
			}
		}
		for _, name := range kept {
			if _, err := os.Lstat(path(name)); err != nil {
				t.Errorf("%s should have been kept: %v", name, err)
			}
		}
	}
}

// writeFiles creates files at slash-separated paths under root.
func writeFiles(t *testing.T, root string, names ...string) {
	t.Helper()
	for _, name := range names {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// A dashboard folder that contains the project or the SDK is not searched, as that would search them too. Only its own dist/ is removed.
func TestCleanTemporaryDashboardFiles_DashboardContainsProject(t *testing.T) {
	for _, tc := range []struct{ name, project, sdk, dashboard string }{
		{"project root", "Game", "Game/MetaplaySDK", "Game"},
		{"parent of the project", "Game", "Game/MetaplaySDK", "."},
		{"parent of the SDK", "Game", "Shared/MetaplaySDK", "Shared"},
		{"SDK root", "Game", "Shared/MetaplaySDK", "Shared/MetaplaySDK"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			kept := []string{
				tc.sdk + "/Scripts/MetaplayImxLinkSdkJsPlugin/dist/plugin.min.js",
				tc.project + "/Assets/dist/library.js",
				"Shared/Other/dist/saved",
			}
			writeFiles(t, root, append(kept, tc.sdk+"/Frontend/Core/dist/index.js", tc.dashboard+"/dist/index.html")...)

			if err := cleanTemporaryDashboardFiles(filepath.Join(root, tc.project), filepath.Join(root, tc.sdk), filepath.Join(root, tc.dashboard)); err != nil {
				t.Fatal(err)
			}
			for _, name := range kept {
				if _, err := os.Lstat(filepath.Join(root, name)); err != nil {
					t.Errorf("%s should have been kept: %v", name, err)
				}
			}
			for _, name := range []string{tc.sdk + "/Frontend/Core/dist", tc.dashboard + "/dist"} {
				if _, err := os.Lstat(filepath.Join(root, name)); !os.IsNotExist(err) {
					t.Errorf("%s was not removed (err: %v)", name, err)
				}
			}
		})
	}
}

// The plugin the SDK ships as a built file is kept even when the dashboard folder is configured around it.
func TestCleanTemporaryDashboardFiles_KeepsShippedPlugin(t *testing.T) {
	for _, dashboard := range []string{"Scripts", "Scripts/MetaplayImxLinkSdkJsPlugin"} {
		root := t.TempDir()
		writeFiles(t, root, "Scripts/MetaplayImxLinkSdkJsPlugin/dist/plugin.min.js", "Frontend/Core/index.ts")
		if err := cleanTemporaryDashboardFiles(filepath.Join(root, "Game"), root, filepath.Join(root, filepath.FromSlash(dashboard))); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Lstat(filepath.Join(root, "Scripts", "MetaplayImxLinkSdkJsPlugin", "dist", "plugin.min.js")); err != nil {
			t.Errorf("dashboard in %s: the plugin should have been kept: %v", dashboard, err)
		}
	}
}

// No dist/ is removed through a link on the way from the project to the SDK frontend or the dashboard. A link above the project does not matter.
func TestCleanTemporaryDashboardFiles_LinkedFolders(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("creating symbolic links on Windows needs a privilege")
	}
	for _, tc := range []struct {
		name, link, target string
		removed            []string
	}{
		{"dashboard", "Game/Backend/Dashboard", "other", []string{"MetaplaySDK/Frontend/Core/dist"}},
		{"parent of the dashboard", "Game/Backend", "other", []string{"MetaplaySDK/Frontend/Core/dist"}},
		{"frontend", "MetaplaySDK/Frontend", "other", []string{"Game/Backend/Dashboard/dist"}},
		{"SDK", "MetaplaySDK", "other", []string{"Game/Backend/Dashboard/dist"}},
		{"parent of the project", "", "", []string{"MetaplaySDK/Frontend/Core/dist", "Game/Backend/Dashboard/dist"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			parent := t.TempDir()
			root := filepath.Join(parent, "real")
			writeFiles(t, root, "Game/metaplay-project.yaml", "MetaplaySDK/version.yaml")
			kept := []string{"other/dist/saved", "other/nested/dist/saved", "other/Dashboard/dist/saved", "other/Frontend/Core/dist/saved"}
			writeFiles(t, root, kept...)
			if tc.link != "" {
				link := filepath.Join(root, filepath.FromSlash(tc.link))
				if err := os.RemoveAll(link); err != nil {
					t.Fatal(err)
				}
				if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(filepath.Join(root, tc.target), link); err != nil {
					t.Fatal(err)
				}
			}
			for _, name := range tc.removed {
				writeFiles(t, root, name+"/index.js")
			}
			linkedParent := filepath.Join(parent, "linked")
			if err := os.Symlink(root, linkedParent); err != nil {
				t.Fatal(err)
			}

			if err := cleanTemporaryDashboardFiles(filepath.Join(linkedParent, "Game"), filepath.Join(linkedParent, "MetaplaySDK"), filepath.Join(linkedParent, "Game", "Backend", "Dashboard")); err != nil {
				t.Fatal(err)
			}
			for _, name := range kept {
				if _, err := os.Lstat(filepath.Join(root, name)); err != nil {
					t.Errorf("%s should have been kept: %v", name, err)
				}
			}
			for _, name := range tc.removed {
				if _, err := os.Lstat(filepath.Join(root, name)); !os.IsNotExist(err) {
					t.Errorf("%s was not removed (err: %v)", name, err)
				}
			}
		})
	}
}

// The paths are relative to the working directory. That or the project itself can be reached through a link.
func TestCleanTemporaryDashboardFiles_RelativePaths(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("creating symbolic links on Windows needs a privilege")
	}
	const top, project, server, other = "real/dist", "real/Game/dist", "real/Game/Backend/dist", "real/Other/dist"
	const aliasTop, aliasOther = "alias/dist", "alias/Other/dist"
	for _, tc := range []struct {
		name, linkTarget, cwd, projectDir, dashboard string
		removed                                      []string
	}{
		{"dashboard is the project", "real/Game", "link", ".", ".", []string{project}},
		{"dashboard is the project, from a subfolder", "real/Game", "link/Backend", "..", ".", []string{project}},
		{"dashboard is above the project", "real/Game", "link", ".", "..", []string{top}},
		{"dashboard is above the project, link above", "real", "link/Game", ".", "..", []string{top}},
		{"dashboard is above a link to the project", "real/Game", ".", "alias/Game", "..", []string{aliasTop}},
		{"dashboard is above a link to the project, from there", "real/Game", "alias", "Game", "..", []string{aliasTop}},
		{"dashboard is above a link to the project, from beside it", "real/Game", "alias/Other", "../Game", "..", []string{aliasTop}},
		{"dashboard is two folders above a link to the project", "real/Game", "alias/Other", "../Game", "../..", nil},
		{"dashboard is the linked project", "real/Game", ".", "alias/Game", ".", []string{project}},
		{"dashboard is in the project", "real/Game", "link/Backend", "..", "Backend", []string{server}},
		{"dashboard is beside the project", "real/Game", "link", ".", "../Other", []string{other}},
		{"dashboard is beside the project and a link", "real/Game", "link", ".", "../LinkedOther", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			sdk := filepath.Join(root, "sdk", "MetaplaySDK")
			all := []string{top, project, server, other, aliasTop, aliasOther, "real/Game/Assets/dist"}
			for _, name := range all {
				writeFiles(t, root, name+"/file")
			}
			writeFiles(t, root, "sdk/MetaplaySDK/Frontend/Core/index.ts")
			for link, target := range map[string]string{"link": tc.linkTarget, "alias/Game": "real/Game", "real/LinkedOther": "real/Other"} {
				if err := os.Symlink(filepath.Join(root, target), filepath.Join(root, link)); err != nil {
					t.Fatal(err)
				}
			}
			t.Chdir(filepath.Join(root, tc.cwd))

			if err := cleanTemporaryDashboardFiles(tc.projectDir, sdk, filepath.Join(tc.projectDir, tc.dashboard)); err != nil {
				t.Fatal(err)
			}
			for _, name := range all {
				_, err := os.Lstat(filepath.Join(root, name))
				if want := slices.Contains(tc.removed, name); os.IsNotExist(err) != want {
					t.Errorf("%s: removed = %v, want %v", name, !want, want)
				}
			}
		})
	}
}

// A folder that cannot be read is skipped, and a dashboard folder that does not exist is not an error.
func TestCleanTemporaryDashboardFiles_UnreadableFolder(t *testing.T) {
	root := t.TempDir()
	sdk := filepath.Join(root, "MetaplaySDK")
	dashboard := filepath.Join(root, "Dashboard")
	writeFiles(t, root, "MetaplaySDK/Frontend/Core/index.ts")
	if err := cleanTemporaryDashboardFiles(root, sdk, dashboard); err != nil {
		t.Errorf("missing dashboard folder: %v", err)
	}

	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs a folder this user cannot read")
	}
	writeFiles(t, root, "Dashboard/locked/a", "Dashboard/nested/dist/a", "Dashboard/node_modules/a")
	locked := filepath.Join(dashboard, "locked")
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })
	if err := cleanTemporaryDashboardFiles(root, sdk, dashboard); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"nested/dist", "node_modules"} {
		if _, err := os.Lstat(filepath.Join(dashboard, name)); !os.IsNotExist(err) {
			t.Errorf("%s was not removed (err: %v)", name, err)
		}
	}
}
