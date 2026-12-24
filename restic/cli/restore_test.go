package cli

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-logr/logr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/k8up-io/k8up/v2/restic/cfg"
)

// fakeResticScript answers "snapshots" and "ls" like restic does and lets the
// "restore" and "dump" subcommands exit with the given code.
const fakeResticScript = `#!/bin/sh
case "$1" in
snapshots)
	echo '[{"id":"abc123","time":"2026-10-01T00:00:00Z","paths":["/data/pvc"]}]'
	;;
ls)
	echo '{"id":"abc123","paths":["/data/pvc"],"struct_type":"snapshot"}'
	echo '{"type":"dir","path":"/data/pvc","struct_type":"node"}'
	;;
restore|dump)
	echo "partial data"
	echo "restore failed" >&2
	exit RESTORE_EXIT_CODE
	;;
esac
`

func newFakeRestic(t *testing.T, restoreExitCode string, stats StatsHandler) *Restic {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "restic")
	script := []byte(strings.ReplaceAll(fakeResticScript, "RESTORE_EXIT_CODE", restoreExitCode))
	require.NoError(t, os.WriteFile(bin, script, 0o755))

	return &Restic{
		resticPath:   bin,
		logger:       logr.Discard(),
		ctx:          context.Background(),
		globalFlags:  Flags{},
		statsHandler: stats,
	}
}

func TestRestore_FolderRestore(t *testing.T) {
	tests := map[string]struct {
		restoreExitCode string
		expectErr       bool
		expectWebhook   bool
	}{
		"GivenResticRestoreSucceeds_ThenReturnNilAndSendWebhook": {
			restoreExitCode: "0",
			expectErr:       false,
			expectWebhook:   true,
		},
		"GivenResticRestoreFails_ThenReturnErrorAndSkipWebhook": {
			restoreExitCode: "1",
			expectErr:       true,
			expectWebhook:   false,
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			originalConfig := cfg.Config
			defer func() { cfg.Config = originalConfig }()
			cfg.Config = &cfg.Configuration{RestoreTrimPath: true}

			stats := &mockStatsHandler{}
			r := newFakeRestic(t, tc.restoreExitCode, stats)

			err := r.Restore("abc123", RestoreOptions{
				RestoreType: FolderRestore,
				RestoreDir:  t.TempDir(),
			}, nil, nil)

			if tc.expectErr {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
			}
			assert.Equal(t, tc.expectWebhook, stats.webhookCalled)
		})
	}
}

// newFakeS3 returns a server that accepts one multipart upload and records
// whether it was completed, which is what makes the object appear in a bucket.
func newFakeS3(t *testing.T, completed *atomic.Bool) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		switch {
		case r.URL.Query().Has("location"):
			_, _ = io.WriteString(w, `<LocationConstraint>us-east-1</LocationConstraint>`)
		case r.Method == http.MethodPost && r.URL.Query().Has("uploads"):
			_, _ = io.WriteString(w, `<InitiateMultipartUploadResult><UploadId>1</UploadId></InitiateMultipartUploadResult>`)
		case r.Method == http.MethodPost && r.URL.Query().Has("uploadId"):
			completed.Store(true)
			_, _ = io.WriteString(w, `<CompleteMultipartUploadResult><Bucket>bucket</Bucket></CompleteMultipartUploadResult>`)
		case r.Method == http.MethodPut:
			w.Header().Set("ETag", `"1"`)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestRestore_S3Restore(t *testing.T) {
	tests := map[string]struct {
		dumpExitCode  string
		expectErr     bool
		expectWebhook bool
		expectObject  bool
	}{
		"GivenResticDumpSucceeds_ThenStoreArchiveAndSendWebhook": {
			dumpExitCode:  "0",
			expectErr:     false,
			expectWebhook: true,
			expectObject:  true,
		},
		"GivenResticDumpFails_ThenReturnErrorAndDiscardArchive": {
			dumpExitCode:  "1",
			expectErr:     true,
			expectWebhook: false,
			expectObject:  false,
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			var completed atomic.Bool
			srv := newFakeS3(t, &completed)
			stats := &mockStatsHandler{}
			r := newFakeRestic(t, tc.dumpExitCode, stats)

			err := r.Restore("abc123", RestoreOptions{
				RestoreType:   S3Restore,
				S3Destination: S3Bucket{Endpoint: srv.URL + "/bucket"},
			}, nil, nil)

			if tc.expectErr {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
			}
			assert.Equal(t, tc.expectWebhook, stats.webhookCalled)
			if tc.expectObject {
				assert.True(t, completed.Load())
			} else {
				// an upload still running in the background must not complete either
				assert.Never(t, completed.Load, 500*time.Millisecond, 10*time.Millisecond)
			}
		})
	}
}

// twoSnapshotsScript lists two snapshots, only the dump of the first one fails.
const twoSnapshotsScript = `#!/bin/sh
case "$1" in
snapshots)
	echo '[{"id":"bad111","paths":["/data/pvc"]},{"id":"good222","paths":["/data/pvc"]}]'
	;;
dump)
	[ "$2" != bad111 ]
	;;
esac
`

func TestRestore_S3Archive(t *testing.T) {
	var completed atomic.Bool
	srv := newFakeS3(t, &completed)
	r := newFakeRestic(t, "0", &mockStatsHandler{})
	require.NoError(t, os.WriteFile(r.resticPath, []byte(twoSnapshotsScript), 0o755))

	err := r.Archive(RestoreOptions{
		RestoreType:   S3Restore,
		S3Destination: S3Bucket{Endpoint: srv.URL + "/bucket"},
	}, nil, nil)

	assert.ErrorContains(t, err, "bad111")
	assert.True(t, completed.Load(), "the snapshot after the failing one must be archived")
}

func TestRestore_S3ArchiveSnapshotsFail(t *testing.T) {
	r := newFakeRestic(t, "0", &mockStatsHandler{})
	require.NoError(t, os.WriteFile(r.resticPath, []byte("#!/bin/sh\nexit 7\n"), 0o755))

	err := r.Archive(RestoreOptions{RestoreType: S3Restore}, nil, nil)

	assert.ErrorContains(t, err, "could not list snapshots")
}
