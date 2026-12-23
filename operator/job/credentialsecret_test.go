package job

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	k8upv1 "github.com/k8up-io/k8up/v2/api/v1"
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

func TestPrepareCredentialEnv(t *testing.T) {
	t.Run("converts global literals and sets annotation", func(t *testing.T) {
		jobObj := &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Name: "check-demo"}}
		env := []corev1.EnvVar{
			{Name: cfg.ResticPasswordEnvName, Value: "pw"},
			{Name: "STATS_URL", Value: "x"},
		}

		got := PrepareCredentialEnv(jobObj, env)

		secretName := jobObj.Annotations[CredentialSecretAnnotation]
		require.NotEmpty(t, secretName)
		assert.Empty(t, validation.IsDNS1123Label(secretName))
		assertSecretRef(t, got, cfg.ResticPasswordEnvName, secretName)
		assert.Equal(t, "x", envVarByName(t, got, "STATS_URL").Value)
		assert.Equal(t, "pw", envVarByName(t, env, cfg.ResticPasswordEnvName).Value)
	})

	t.Run("leaves backend refs alone", func(t *testing.T) {
		jobObj := &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Name: "check-demo"}}
		env := []corev1.EnvVar{{
			Name: cfg.ResticPasswordEnvName,
			ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{
				LocalObjectReference: corev1.LocalObjectReference{Name: "backend-secret"},
				Key:                  "pw",
			}},
		}}

		got := PrepareCredentialEnv(jobObj, env)

		assert.Equal(t, env, got)
		assert.Empty(t, jobObj.Annotations[CredentialSecretAnnotation])
	})

	t.Run("reuses an existing annotation", func(t *testing.T) {
		jobObj := &batchv1.Job{ObjectMeta: metav1.ObjectMeta{
			Name:        "check-demo",
			Annotations: map[string]string{CredentialSecretAnnotation: "existing-secret"},
		}}
		got := PrepareCredentialEnv(jobObj, []corev1.EnvVar{{Name: cfg.AwsAccessKeyIDEnvName, Value: "id"}})

		assertSecretRef(t, got, cfg.AwsAccessKeyIDEnvName, "existing-secret")
		assert.Equal(t, "existing-secret", jobObj.Annotations[CredentialSecretAnnotation])
	})
}

func TestEnsureCredentialSecret_CreatesSecretWithOwner(t *testing.T) {
	oldConfig := cfg.Config
	t.Cleanup(func() { cfg.Config = oldConfig })
	cfg.Config = &cfg.Configuration{
		GlobalRepoPassword: "repo-password",
		GlobalAccessKey:    "access-id",
	}
	scheme := runtime.NewScheme()
	require.NoError(t, clientgoscheme.AddToScheme(scheme))

	const secretName = "k8up-cred-test"
	jobObj := &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:        "backup-job",
			Namespace:   "ns",
			UID:         types.UID("job-uid"),
			Annotations: map[string]string{CredentialSecretAnnotation: secretName},
		},
		Spec: batchv1.JobSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
			Containers: []corev1.Container{{Env: []corev1.EnvVar{
				{Name: cfg.ResticPasswordEnvName, ValueFrom: secretEnvRef(secretName, cfg.ResticPasswordEnvName)},
				{Name: cfg.AwsAccessKeyIDEnvName, ValueFrom: secretEnvRef(secretName, cfg.AwsAccessKeyIDEnvName)},
				{Name: cfg.AwsSecretAccessKeyEnvName, ValueFrom: secretEnvRef("user-secret", cfg.AwsSecretAccessKeyEnvName)},
			}}},
		}}},
	}
	c := fake.NewClientBuilder().WithScheme(scheme).Build()

	require.NoError(t, EnsureCredentialSecret(context.Background(), c, jobObj))

	secret := &corev1.Secret{}
	require.NoError(t, c.Get(context.Background(), client.ObjectKey{Namespace: "ns", Name: secretName}, secret))
	assert.Equal(t, map[string][]byte{
		cfg.ResticPasswordEnvName: []byte("repo-password"),
		cfg.AwsAccessKeyIDEnvName: []byte("access-id"),
	}, secret.Data)
	assert.Equal(t, corev1.SecretTypeOpaque, secret.Type)
	require.NotNil(t, secret.Immutable)
	assert.True(t, *secret.Immutable)
	require.Len(t, secret.OwnerReferences, 1)
	assert.Equal(t, "Job", secret.OwnerReferences[0].Kind)
	assert.Equal(t, jobObj.Name, secret.OwnerReferences[0].Name)
	assert.Equal(t, jobObj.UID, secret.OwnerReferences[0].UID)
	require.NotNil(t, secret.OwnerReferences[0].Controller)
	assert.True(t, *secret.OwnerReferences[0].Controller)
	require.NotNil(t, secret.OwnerReferences[0].BlockOwnerDeletion)
	assert.False(t, *secret.OwnerReferences[0].BlockOwnerDeletion)
}

func TestEnsureCredentialSecret_AlreadyExists(t *testing.T) {
	oldConfig := cfg.Config
	t.Cleanup(func() { cfg.Config = oldConfig })
	cfg.Config = &cfg.Configuration{GlobalRepoPassword: "repo-password"}
	scheme := runtime.NewScheme()
	require.NoError(t, clientgoscheme.AddToScheme(scheme))

	const secretName = "k8up-cred-test"
	existing := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: secretName, Namespace: "ns"},
		Data:       map[string][]byte{cfg.ResticPasswordEnvName: []byte("old")},
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(existing).Build()
	jobObj := &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:        "backup-job",
			Namespace:   "ns",
			UID:         types.UID("job-uid"),
			Annotations: map[string]string{CredentialSecretAnnotation: secretName},
		},
		Spec: batchv1.JobSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
			Containers: []corev1.Container{{Env: []corev1.EnvVar{
				{Name: cfg.ResticPasswordEnvName, ValueFrom: secretEnvRef(secretName, cfg.ResticPasswordEnvName)},
			}}},
		}}},
	}

	require.NoError(t, EnsureCredentialSecret(context.Background(), c, jobObj))

	got := &corev1.Secret{}
	require.NoError(t, c.Get(context.Background(), client.ObjectKey{Namespace: "ns", Name: secretName}, got))
	assert.Equal(t, []byte("old"), got.Data[cfg.ResticPasswordEnvName])
}

func TestEnsureCredentialSecret_MissingGlobalValue(t *testing.T) {
	oldConfig := cfg.Config
	t.Cleanup(func() { cfg.Config = oldConfig })
	cfg.Config = &cfg.Configuration{}
	scheme := runtime.NewScheme()
	require.NoError(t, clientgoscheme.AddToScheme(scheme))

	const secretName = "k8up-cred-test"
	c := fake.NewClientBuilder().WithScheme(scheme).Build()
	jobObj := &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:        "backup-job",
			Namespace:   "ns",
			UID:         types.UID("job-uid"),
			Annotations: map[string]string{CredentialSecretAnnotation: secretName},
		},
		Spec: batchv1.JobSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
			Containers: []corev1.Container{{Env: []corev1.EnvVar{
				{Name: cfg.ResticPasswordEnvName, ValueFrom: secretEnvRef(secretName, cfg.ResticPasswordEnvName)},
			}}},
		}}},
	}

	err := EnsureCredentialSecret(context.Background(), c, jobObj)

	require.ErrorContains(t, err, cfg.ResticPasswordEnvName)
	secrets := &corev1.SecretList{}
	require.NoError(t, c.List(context.Background(), secrets))
	assert.Empty(t, secrets.Items)
}

func TestEnsureCredentialSecret_NoAnnotation(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, clientgoscheme.AddToScheme(scheme))
	c := fake.NewClientBuilder().WithScheme(scheme).Build()
	jobObj := &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "backup-job", Namespace: "ns"},
		Spec: batchv1.JobSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
			Containers: []corev1.Container{{Env: []corev1.EnvVar{
				{Name: cfg.ResticPasswordEnvName, Value: "plain"},
			}}},
		}}},
	}

	require.NoError(t, EnsureCredentialSecret(context.Background(), c, jobObj))

	secrets := &corev1.SecretList{}
	require.NoError(t, c.List(context.Background(), secrets))
	assert.Empty(t, secrets.Items)
}

func TestGlobalCredentialValue(t *testing.T) {
	oldConfig := cfg.Config
	t.Cleanup(func() { cfg.Config = oldConfig })
	cfg.Config = &cfg.Configuration{
		GlobalRepoPassword:             "repo-password",
		GlobalAccessKey:                "access-id",
		GlobalSecretAccessKey:          "secret-key",
		GlobalRestoreS3AccessKey:       "restore-id",
		GlobalRestoreS3SecretAccessKey: "restore-secret",
	}

	expected := map[string]string{
		cfg.ResticPasswordEnvName:           "repo-password",
		cfg.AwsAccessKeyIDEnvName:           "access-id",
		cfg.AwsSecretAccessKeyEnvName:       "secret-key",
		cfg.RestoreS3AccessKeyIDEnvName:     "restore-id",
		cfg.RestoreS3SecretAccessKeyEnvName: "restore-secret",
	}
	for name, want := range expected {
		got, ok := globalCredentialValue(name)
		require.True(t, ok, name)
		assert.Equal(t, want, got, name)
	}
	_, ok := globalCredentialValue("STATS_URL")
	assert.False(t, ok)
}

func TestReconcileJobStatus_DoesNotBlockStatusUpdateWhenCredentialRepairFails(t *testing.T) {
	oldConfig := cfg.Config
	t.Cleanup(func() { cfg.Config = oldConfig })
	cfg.Config = &cfg.Configuration{}
	scheme := runtime.NewScheme()
	require.NoError(t, clientgoscheme.AddToScheme(scheme))
	require.NoError(t, k8upv1.AddToScheme(scheme))
	const secretName = "k8up-cred-fixed"
	backup := &k8upv1.Backup{ObjectMeta: metav1.ObjectMeta{Name: "backup", Namespace: "ns"}}
	jobObj := &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:        "backup-job",
			Namespace:   "ns",
			UID:         types.UID("job-uid"),
			Annotations: map[string]string{CredentialSecretAnnotation: secretName},
		},
		Spec: batchv1.JobSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
			Containers: []corev1.Container{{Env: []corev1.EnvVar{{
				Name:      cfg.ResticPasswordEnvName,
				ValueFrom: secretEnvRef(secretName, cfg.ResticPasswordEnvName),
			}}}},
		}}},
	}
	c := fake.NewClientBuilder().
		WithScheme(scheme).
		WithStatusSubresource(&k8upv1.Backup{}).
		WithObjects(backup, jobObj).
		Build()

	err := ReconcileJobStatus(context.Background(), client.ObjectKeyFromObject(jobObj), c, backup)

	require.NoError(t, err)
	updated := &k8upv1.Backup{}
	require.NoError(t, c.Get(context.Background(), client.ObjectKeyFromObject(backup), updated))
	assert.True(t, updated.Status.HasStarted())
}

func TestReconcileJobStatus_EnsuresCredentialSecret(t *testing.T) {
	oldConfig := cfg.Config
	t.Cleanup(func() { cfg.Config = oldConfig })
	cfg.Config = &cfg.Configuration{GlobalRepoPassword: "repo-password"}
	scheme := runtime.NewScheme()
	require.NoError(t, clientgoscheme.AddToScheme(scheme))
	require.NoError(t, k8upv1.AddToScheme(scheme))
	const secretName = "k8up-cred-fixed"
	backup := &k8upv1.Backup{ObjectMeta: metav1.ObjectMeta{Name: "backup", Namespace: "ns"}}
	jobObj := &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:        "backup-job",
			Namespace:   "ns",
			UID:         types.UID("job-uid"),
			Annotations: map[string]string{CredentialSecretAnnotation: secretName},
		},
		Spec: batchv1.JobSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
			Containers: []corev1.Container{{Env: []corev1.EnvVar{{
				Name:      cfg.ResticPasswordEnvName,
				ValueFrom: secretEnvRef(secretName, cfg.ResticPasswordEnvName),
			}}}},
		}}},
	}
	c := fake.NewClientBuilder().
		WithScheme(scheme).
		WithStatusSubresource(&k8upv1.Backup{}).
		WithObjects(backup, jobObj).
		Build()

	err := ReconcileJobStatus(context.Background(), client.ObjectKeyFromObject(jobObj), c, backup)

	require.NoError(t, err)
	secret := &corev1.Secret{}
	require.NoError(t, c.Get(context.Background(), client.ObjectKey{Namespace: "ns", Name: secretName}, secret))
	assert.Equal(t, []byte("repo-password"), secret.Data[cfg.ResticPasswordEnvName])
}

func secretEnvRef(secretName, key string) *corev1.EnvVarSource {
	return &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{
		LocalObjectReference: corev1.LocalObjectReference{Name: secretName},
		Key:                  key,
	}}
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
