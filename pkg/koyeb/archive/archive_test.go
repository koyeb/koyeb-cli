package archive

import (
	"archive/tar"
	"compress/gzip"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type tarEntry struct {
	typeflag byte
	linkname string
	body     string
}

func readTarEntries(t *testing.T, f *os.File) map[string]tarEntry {
	t.Helper()

	_, err := f.Seek(0, io.SeekStart)
	require.NoError(t, err)

	gzr, err := gzip.NewReader(f)
	require.NoError(t, err)
	defer gzr.Close()

	tr := tar.NewReader(gzr)
	entries := make(map[string]tarEntry)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		require.NoError(t, err)

		var body []byte
		if hdr.Typeflag == tar.TypeReg {
			body, err = io.ReadAll(tr)
			require.NoError(t, err)
		}
		entries[hdr.Name] = tarEntry{
			typeflag: hdr.Typeflag,
			linkname: hdr.Linkname,
			body:     string(body),
		}
	}
	return entries
}

func TestArchivePreservesSymlinkTargets(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks require elevated privileges on Windows")
	}

	root := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, "hello.txt"), []byte("hello koyeb"), 0o644))
	require.NoError(t, os.MkdirAll(filepath.Join(root, "sub"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(root, "sub", "nested.txt"), []byte("nested"), 0o644))
	require.NoError(t, os.MkdirAll(filepath.Join(root, "node_modules"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(root, "node_modules", "ignored.js"), []byte("skip"), 0o644))

	// File symlink, nested relative symlink, directory symlink, self-loop symlink, dangling symlink,
	// absolute-target symlink (stored verbatim), and a long symlink target (>100 bytes, requiring PAX header encoding).
	longTarget := filepath.Join("sub", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa.txt")
	absTarget := "/etc/hostname"
	require.NoError(t, os.Symlink("hello.txt", filepath.Join(root, "link.txt")))
	require.NoError(t, os.Symlink("../hello.txt", filepath.Join(root, "sub", "rel.txt")))
	require.NoError(t, os.Symlink("sub", filepath.Join(root, "dirlink")))
	require.NoError(t, os.Symlink(".", filepath.Join(root, "loop")))
	require.NoError(t, os.Symlink("missing.txt", filepath.Join(root, "dangling")))
	require.NoError(t, os.Symlink(absTarget, filepath.Join(root, "abslink")))
	require.NoError(t, os.Symlink(longTarget, filepath.Join(root, "longlink")))

	tb, err := Archive(root, []string{"node_modules"})
	require.NoError(t, err)
	defer tb.Close()

	entries := readTarEntries(t, tb.File)

	assert.Equal(t, tarEntry{typeflag: tar.TypeReg, body: "hello koyeb"}, entries["hello.txt"])
	assert.Equal(t, tarEntry{typeflag: tar.TypeReg, body: "nested"}, entries["sub/nested.txt"])
	assert.Equal(t, tarEntry{typeflag: tar.TypeSymlink, linkname: "hello.txt"}, entries["link.txt"])
	assert.Equal(t, tarEntry{typeflag: tar.TypeSymlink, linkname: "../hello.txt"}, entries["sub/rel.txt"])
	assert.Equal(t, tarEntry{typeflag: tar.TypeSymlink, linkname: "sub"}, entries["dirlink"])
	assert.Equal(t, tarEntry{typeflag: tar.TypeSymlink, linkname: "."}, entries["loop"])
	assert.Equal(t, tarEntry{typeflag: tar.TypeSymlink, linkname: "missing.txt"}, entries["dangling"])
	assert.Equal(t, tarEntry{typeflag: tar.TypeSymlink, linkname: absTarget}, entries["abslink"])
	assert.Equal(t, tarEntry{typeflag: tar.TypeSymlink, linkname: longTarget}, entries["longlink"])
	assert.NotContains(t, entries, "node_modules")
	assert.NotContains(t, entries, "node_modules/ignored.js")

	if tarBin, lookErr := exec.LookPath("tar"); lookErr == nil {
		extractDir := t.TempDir()
		out, err := exec.Command(tarBin, "-xzf", tb.File.Name(), "-C", extractDir).CombinedOutput()
		require.NoError(t, err, "tar extraction failed: %s", string(out))

		gotTarget, err := os.Readlink(filepath.Join(extractDir, "link.txt"))
		require.NoError(t, err)
		assert.Equal(t, "hello.txt", gotTarget)

		gotAbsTarget, err := os.Readlink(filepath.Join(extractDir, "abslink"))
		require.NoError(t, err)
		assert.Equal(t, absTarget, gotAbsTarget)

		gotContent, err := os.ReadFile(filepath.Join(extractDir, "sub", "rel.txt"))
		require.NoError(t, err)
		assert.Equal(t, "hello koyeb", string(gotContent))
	}
}

func TestArchiveThroughSymlinkedRoot(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks require elevated privileges on Windows")
	}

	parent := t.TempDir()
	realDir := filepath.Join(parent, "real")
	require.NoError(t, os.MkdirAll(realDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(realDir, "hello.txt"), []byte("from symlink root"), 0o644))
	require.NoError(t, os.Symlink("hello.txt", filepath.Join(realDir, "link.txt")))

	linkRoot := filepath.Join(parent, "app-link")
	require.NoError(t, os.Symlink(realDir, linkRoot))

	tb, err := Archive(linkRoot, nil)
	require.NoError(t, err)
	defer tb.Close()

	entries := readTarEntries(t, tb.File)

	assert.Equal(t, tarEntry{typeflag: tar.TypeDir}, entries["."])
	assert.Equal(t, tarEntry{typeflag: tar.TypeReg, body: "from symlink root"}, entries["hello.txt"])
	assert.Equal(t, tarEntry{typeflag: tar.TypeSymlink, linkname: "hello.txt"}, entries["link.txt"])

	if tarBin, lookErr := exec.LookPath("tar"); lookErr == nil {
		extractDir := t.TempDir()
		out, err := exec.Command(tarBin, "-xzf", tb.File.Name(), "-C", extractDir).CombinedOutput()
		require.NoError(t, err, "tar extraction failed: %s", string(out))

		gotContent, err := os.ReadFile(filepath.Join(extractDir, "link.txt"))
		require.NoError(t, err)
		assert.Equal(t, "from symlink root", string(gotContent))
	}
}
