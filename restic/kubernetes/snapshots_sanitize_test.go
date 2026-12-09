package kubernetes

import (
	"context"
	"testing"

	k8upv1 "github.com/k8up-io/k8up/v2/api/v1"
	"github.com/k8up-io/k8up/v2/restic/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestSanitizeRepositoryURL(t *testing.T) {
	tests := map[string]struct {
		input    string
		expected string
	}{
		"REST with credentials": {
			input:    "rest:https://backup:secret@backup.example.com/repo",
			expected: "rest:https://backup.example.com/repo",
		},
		"REST with user only": {
			input:    "rest:https://user@backup.example.com/repo",
			expected: "rest:https://backup.example.com/repo",
		},
		"S3 no credentials": {
			input:    "s3:http://minio:9000/bucket",
			expected: "s3:http://minio:9000/bucket",
		},
		"Azure no credentials": {
			input:    "azure:container:/path",
			expected: "azure:container:/path",
		},
		"REST with env var placeholders": {
			input:    "rest:https://$(USER):$(PASSWORD)@backup.example.com/repo",
			expected: "rest:https://backup.example.com/repo",
		},
		"empty string": {
			input:    "",
			expected: "",
		},
		"local path": {
			input:    "/tmp/restic-repo",
			expected: "/tmp/restic-repo",
		},
		"scheme only": {
			input:    "s3:",
			expected: "s3:",
		},
		"windows drive letter": {
			input:    "C:\\path\\to\\repo",
			expected: "C:\\path\\to\\repo",
		},
		"url scheme": {
			input:    "http://example.com/repo",
			expected: "http://example.com/repo",
		},
		"url scheme with credentials": {
			input:    "http://backup:secret@example.com/repo",
			expected: "http://example.com/repo",
		},
		"REST scheme only": {
			input:    "rest:",
			expected: "rest:",
		},
		"REST without credentials": {
			input:    "rest:https://backup.example.com/repo",
			expected: "rest:https://backup.example.com/repo",
		},
		"REST with credentials and port": {
			input:    "rest:http://backup:secret@localhost:8000/repo/sub",
			expected: "rest:http://localhost:8000/repo/sub",
		},
		"REST with credentials and no path": {
			input:    "rest:http://backup:secret@localhost:8000",
			expected: "rest:http://localhost:8000",
		},
		"REST with credentials and trailing slash": {
			input:    "rest:https://backup:secret@backup.example.com/",
			expected: "rest:https://backup.example.com/",
		},
		"REST with percent-encoded password": {
			input:    "rest:https://backup:p%40ss%3Aw0rd@backup.example.com/repo",
			expected: "rest:https://backup.example.com/repo",
		},
		"REST with unescaped @ in password": {
			input:    "rest:https://backup:p@ss@backup.example.com/repo",
			expected: "rest:https://backup.example.com/repo",
		},
		"REST with invalid escape in password": {
			input:    "rest:https://backup:100%@backup.example.com/repo",
			expected: "rest:https://backup.example.com/repo",
		},
		"REST with @ in path only": {
			input:    "rest:https://backup.example.com/repo@2024",
			expected: "rest:https://backup.example.com/repo@2024",
		},
		"REST with IPv6 host": {
			input:    "rest:http://backup:secret@[::1]:8000/repo",
			expected: "rest:http://[::1]:8000/repo",
		},
		"REST with query": {
			input:    "rest:https://backup:secret@backup.example.com/repo?x=1",
			expected: "rest:https://backup.example.com/repo?x=1",
		},
		"S3 with credentials": {
			input:    "s3:https://key:secret@s3.example.com/bucket",
			expected: "s3:https://s3.example.com/bucket",
		},
		"Swift no credentials": {
			input:    "swift:container:/path",
			expected: "swift:container:/path",
		},
		"B2 no credentials": {
			input:    "b2:bucket:path",
			expected: "b2:bucket:path",
		},
		"GCS no credentials": {
			input:    "gs:bucket:/path",
			expected: "gs:bucket:/path",
		},
		"unknown prefix is not split off": {
			input:    "sftp:user@host:/srv/restic-repo",
			expected: "sftp:user@host:/srv/restic-repo",
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			result := sanitizeRepositoryURL(tc.input)
			assert.Equal(t, tc.expected, result)
		})
	}
}

func Test_filterAndConvert_StoresSanitizedRepository(t *testing.T) {
	snaps := []dto.Snapshot{{ID: "0123456789abcdef", Hostname: "ns"}}
	got := filterAndConvert(snaps, "ns", sanitizeRepositoryURL("rest:https://backup:secret@host/repo"))
	require.Len(t, got.Items, 1)
	assert.Equal(t, "rest:https://host/repo", *got.Items[0].Spec.Repository)
}

func Test_filterByRepo_IgnoresCredentials(t *testing.T) {
	list := &k8upv1.SnapshotList{Items: []k8upv1.Snapshot{
		{Spec: k8upv1.SnapshotSpec{Repository: ptr.To("rest:https://backup:secret@host/repo")}},
		{Spec: k8upv1.SnapshotSpec{Repository: ptr.To("rest:https://host/repo")}},
		{Spec: k8upv1.SnapshotSpec{Repository: ptr.To("rest:https://host/other")}},
		{Spec: k8upv1.SnapshotSpec{}},
	}}

	for _, repo := range []string{"rest:https://host/repo", "rest:https://backup:secret@host/repo"} {
		got := filterByRepo(list, repo)
		assert.Len(t, got.Items, 2, "repo %q", repo)
	}
}

func Test_removeCredentialsFromSnapshots(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, k8upv1.AddToScheme(scheme))

	withCredentials := k8upv1.Snapshot{
		ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "ns"},
		Spec:       k8upv1.SnapshotSpec{ID: ptr.To("a"), Repository: ptr.To("rest:https://backup:secret@host/repo")},
	}
	clean := k8upv1.Snapshot{
		ObjectMeta: metav1.ObjectMeta{Name: "b", Namespace: "ns"},
		Spec:       k8upv1.SnapshotSpec{ID: ptr.To("b"), Repository: ptr.To("rest:https://host/repo")},
	}
	kube := fake.NewClientBuilder().WithScheme(scheme).WithObjects(&withCredentials, &clean).Build()

	list := &k8upv1.SnapshotList{Items: []k8upv1.Snapshot{withCredentials, clean}}
	require.NoError(t, removeCredentialsFromSnapshots(context.Background(), list, "rest:https://host/repo", kube))

	for _, name := range []string{"a", "b"} {
		got := &k8upv1.Snapshot{}
		require.NoError(t, kube.Get(context.Background(), client.ObjectKey{Namespace: "ns", Name: name}, got))
		assert.Equal(t, "rest:https://host/repo", *got.Spec.Repository, "snapshot %s", name)
	}
}
