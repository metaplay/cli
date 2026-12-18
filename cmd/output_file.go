/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"os"
	"path/filepath"

	clierrors "github.com/metaplay/cli/internal/errors"
)

// checkOutputPath checks that an output file can be written to path, before the work that
// produces it: that it is not a directory or other non-regular file, and that an existing file can
// be opened for writing. exampleName is a file name to suggest when path is a directory. Whether a
// new file can be created in the directory is left to the write.
func checkOutputPath(path, exampleName string) error {
	info, err := os.Stat(path)
	switch {
	case os.IsNotExist(err):
		return nil
	case err != nil:
		return clierrors.Wrapf(err, "Cannot use %s as the output file", path).
			WithSuggestion("Give a path to a file that can be written")
	case info.IsDir():
		return clierrors.Newf("The output path %s is a directory", path).
			WithSuggestion("Give a file name, eg, " + filepath.Join(path, exampleName))
	case !info.Mode().IsRegular():
		// The output is a regular file. Refuse, eg, a device or a named pipe
		return clierrors.Newf("The output path %s is not a regular file", path).
			WithSuggestion("Give a path to a regular file, or to one that does not exist yet")
	}
	file, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err == nil {
		err = file.Close()
	}
	if err != nil {
		return clierrors.Wrapf(err, "Cannot write to the output file %s", path).
			WithSuggestion("Check that the file is writable and not open in another program")
	}
	return nil
}
