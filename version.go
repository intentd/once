package once

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// VersionFrom is a version made from files: the task runs again when they
// change, and not otherwise (a rebuilt image with the same files keeps it).
// Each path is a file or a directory, walked in full; what counts is each
// file's path, relative to the path given, and its contents, not times or
// permissions. A path that doesn't exist is an error, so a typo can't give
// every release the same version.
//
// A mounted ConfigMap or Secret works: Kubernetes writes each file as a
// link into a timestamped folder (..data, ..2026_12_05_…), different in
// every pod. Names starting with .. are skipped, and links to files are read
// through, so only the files and their contents count.
func VersionFrom(paths ...string) (string, error) {
	if len(paths) == 0 {
		return "", fmt.Errorf("version from: no paths")
	}
	sum := sha256.New()
	for i, root := range paths {
		var files []string
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if path != root && strings.HasPrefix(d.Name(), "..") {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if d.Type()&fs.ModeSymlink != 0 {
				info, err := os.Stat(path) // through the link
				if err != nil {
					return err
				}
				if info.IsDir() {
					return nil // a linked folder: its files are counted where they are
				}
			}
			if !d.IsDir() {
				files = append(files, path)
			}
			return nil
		})
		if err != nil {
			return "", fmt.Errorf("version from %s: %w", root, err)
		}
		sort.Strings(files)
		for _, path := range files {
			rel, err := filepath.Rel(root, path)
			if err != nil {
				return "", err
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return "", fmt.Errorf("version from %s: %w", path, err)
			}
			// The path's index keeps two paths with the same files apart.
			fmt.Fprintf(sum, "%d\x00%s\x00%d\x00", i, filepath.ToSlash(rel), len(data))
			sum.Write(data)
		}
	}
	return "files-" + hex.EncodeToString(sum.Sum(nil))[:12], nil
}
