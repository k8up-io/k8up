package job

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/k8up-io/k8up/v2/operator/cfg"
)

func TestRewriteGlobalCredentialEnv(t *testing.T) {
	const secretName = "job-creds"
	backendRef := &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{
		LocalObjectReference: corev1.LocalObjectReference{Name: "backend-secret"},
		Key:                  "pw",
	}}
	input := []corev1.EnvVar{
		{Name: cfg.ResticRepositoryEnvName, Value: "s3:endpoint/bucket"},
		{Name: cfg.ResticPasswordEnvName, Value: "repo-password"},
		{Name: cfg.AwsAccessKeyIDEnvName, Value: "access-id"},
		{Name: cfg.AwsSecretAccessKeyEnvName, ValueFrom: backendRef},
		{Name: cfg.RestoreS3AccessKeyIDEnvName, Value: "restore-id"},
		{Name: cfg.RestoreS3SecretAccessKeyEnvName, Value: "restore-secret"},
		{Name: "STATS_URL", Value: "https://stats"},
	}

	got, data := rewriteGlobalCredentialEnv(input, secretName)

	assert.Equal(t, map[string][]byte{
		cfg.ResticPasswordEnvName:           []byte("repo-password"),
		cfg.AwsAccessKeyIDEnvName:           []byte("access-id"),
		cfg.RestoreS3AccessKeyIDEnvName:     []byte("restore-id"),
		cfg.RestoreS3SecretAccessKeyEnvName: []byte("restore-secret"),
	}, data)
	assertSecretRef(t, got, cfg.ResticPasswordEnvName, secretName)
	assertSecretRef(t, got, cfg.AwsAccessKeyIDEnvName, secretName)
	assertSecretRef(t, got, cfg.RestoreS3AccessKeyIDEnvName, secretName)
	assertSecretRef(t, got, cfg.RestoreS3SecretAccessKeyEnvName, secretName)
	assert.Equal(t, backendRef, envVarByName(t, got, cfg.AwsSecretAccessKeyEnvName).ValueFrom)
	assert.Equal(t, "s3:endpoint/bucket", envVarByName(t, got, cfg.ResticRepositoryEnvName).Value)
	assert.Equal(t, "https://stats", envVarByName(t, got, "STATS_URL").Value)
	assert.Equal(t, "repo-password", envVarByName(t, input, cfg.ResticPasswordEnvName).Value)
}

func TestRewriteGlobalCredentialEnv_NoLiterals(t *testing.T) {
	backendRef := &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{
		LocalObjectReference: corev1.LocalObjectReference{Name: "user-secret"},
		Key:                  "pw",
	}}
	input := []corev1.EnvVar{
		{Name: cfg.ResticPasswordEnvName, ValueFrom: backendRef},
		{Name: cfg.AwsAccessKeyIDEnvName, Value: ""},
		{Name: "STATS_URL", Value: "x"},
	}

	got, data := rewriteGlobalCredentialEnv(input, "job-creds")

	assert.Empty(t, data)
	assert.Equal(t, input, got)
}

func TestCredentialSecretName(t *testing.T) {
	cases := []struct {
		name    string
		jobName string
	}{
		{name: "normal", jobName: "backup-my-job"},
		{name: "long", jobName: strings.Repeat("a", 120)},
		{name: "longSamePrefix", jobName: strings.Repeat("a", 100) + "b"},
	}
	seen := map[string]bool{}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := credentialSecretName(tc.jobName, "abcde")
			assert.Empty(t, validation.IsDNS1123Label(got))
			assert.LessOrEqual(t, len(got), 63)
			assert.True(t, strings.HasPrefix(got, "k8up-cred-"))
			assert.True(t, strings.HasSuffix(got, "-abcde"))
			assert.False(t, seen[got])
			seen[got] = true
		})
	}

	assert.NotEqual(t, credentialSecretName("backup-a", "abcde"), credentialSecretName("backup-b", "abcde"))
	assert.NotEqual(t, credentialSecretName("backup-a", "abcde"), credentialSecretName("backup-a", "vwxyz"))
}

func TestNewCredentialSecretName(t *testing.T) {
	got := newCredentialSecretName("backup-my-job")
	assert.Empty(t, validation.IsDNS1123Label(got))
	assert.LessOrEqual(t, len(got), 63)
}

func assertSecretRef(t *testing.T, env []corev1.EnvVar, name, secretName string) {
	t.Helper()
	item := envVarByName(t, env, name)
	assert.Empty(t, item.Value)
	require.NotNil(t, item.ValueFrom)
	require.NotNil(t, item.ValueFrom.SecretKeyRef)
	assert.Equal(t, secretName, item.ValueFrom.SecretKeyRef.Name)
	assert.Equal(t, name, item.ValueFrom.SecretKeyRef.Key)
}

func envVarByName(t *testing.T, env []corev1.EnvVar, name string) corev1.EnvVar {
	t.Helper()
	for _, item := range env {
		if item.Name == name {
			return item
		}
	}
	t.Fatalf("env var %q not found", name)
	return corev1.EnvVar{}
}
