package executor

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/k8up-io/k8up/v2/operator/cfg"
	"github.com/k8up-io/k8up/v2/operator/job"
)

func TestCreateOrUpdateJob_NewJobConvertsGlobalCredentials(t *testing.T) {
	oldConfig := cfg.Config
	t.Cleanup(func() { cfg.Config = oldConfig })
	cfg.Config = &cfg.Configuration{GlobalRepoPassword: "repo-password"}
	scheme := runtime.NewScheme()
	require.NoError(t, clientgoscheme.AddToScheme(scheme))
	c := fake.NewClientBuilder().WithScheme(scheme).Build()

	batchJob := &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "check-demo", Namespace: "ns"},
		Spec: batchv1.JobSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
			Containers: []corev1.Container{{Name: "check"}},
		}}},
	}

	err := CreateOrUpdateJob(context.Background(), c, batchJob, func() error {
		batchJob.Spec.Template.Spec.Containers[0].Env = append(
			batchJob.Spec.Template.Spec.Containers[0].Env,
			corev1.EnvVar{Name: cfg.ResticPasswordEnvName, Value: "repo-password"},
			corev1.EnvVar{Name: "STATS_URL", Value: "x"},
		)
		return nil
	})
	require.NoError(t, err)

	stored := &batchv1.Job{}
	require.NoError(t, c.Get(context.Background(), client.ObjectKey{Namespace: "ns", Name: "check-demo"}, stored))
	secretName := stored.Annotations[job.CredentialSecretAnnotation]
	require.NotEmpty(t, secretName)
	env := jobEnvByName(t, stored.Spec.Template.Spec.Containers[0].Env, cfg.ResticPasswordEnvName)
	assert.Empty(t, env.Value)
	require.NotNil(t, env.ValueFrom)
	require.NotNil(t, env.ValueFrom.SecretKeyRef)
	assert.Equal(t, secretName, env.ValueFrom.SecretKeyRef.Name)
	assert.Equal(t, cfg.ResticPasswordEnvName, env.ValueFrom.SecretKeyRef.Key)
	assert.Equal(t, "x", jobEnvByName(t, stored.Spec.Template.Spec.Containers[0].Env, "STATS_URL").Value)

	secret := &corev1.Secret{}
	require.NoError(t, c.Get(context.Background(), client.ObjectKey{Namespace: "ns", Name: secretName}, secret))
	assert.Equal(t, []byte("repo-password"), secret.Data[cfg.ResticPasswordEnvName])
	require.Len(t, secret.OwnerReferences, 1)
	assert.Equal(t, "Job", secret.OwnerReferences[0].Kind)
	assert.Equal(t, stored.Name, secret.OwnerReferences[0].Name)
}

func TestCreateOrUpdateJob_ExistingJobWithoutAnnotationIsUntouched(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, clientgoscheme.AddToScheme(scheme))
	existing := &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "check-demo", Namespace: "ns", UID: "existing-uid"},
		Spec: batchv1.JobSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
			Containers: []corev1.Container{{Name: "check", Env: []corev1.EnvVar{{
				Name: cfg.ResticPasswordEnvName, Value: "plain",
			}}}},
		}}},
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(existing).Build()
	batchJob := &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Name: "check-demo", Namespace: "ns"}}
	called := false

	err := CreateOrUpdateJob(context.Background(), c, batchJob, func() error {
		called = true
		return nil
	})
	require.NoError(t, err)
	assert.False(t, called)

	stored := &batchv1.Job{}
	require.NoError(t, c.Get(context.Background(), client.ObjectKey{Namespace: "ns", Name: "check-demo"}, stored))
	assert.Equal(t, "plain", jobEnvByName(t, stored.Spec.Template.Spec.Containers[0].Env, cfg.ResticPasswordEnvName).Value)
	assert.Empty(t, stored.Annotations[job.CredentialSecretAnnotation])
	secrets := &corev1.SecretList{}
	require.NoError(t, c.List(context.Background(), secrets))
	assert.Empty(t, secrets.Items)
}

func TestCreateOrUpdateJob_ExistingAnnotatedJobRepairsSecret(t *testing.T) {
	oldConfig := cfg.Config
	t.Cleanup(func() { cfg.Config = oldConfig })
	cfg.Config = &cfg.Configuration{GlobalRepoPassword: "repo-password"}
	scheme := runtime.NewScheme()
	require.NoError(t, clientgoscheme.AddToScheme(scheme))
	const secretName = "k8up-cred-fixed"
	existing := &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:        "check-demo",
			Namespace:   "ns",
			UID:         "existing-uid",
			Annotations: map[string]string{job.CredentialSecretAnnotation: secretName},
		},
		Spec: batchv1.JobSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
			Containers: []corev1.Container{{Name: "check", Env: []corev1.EnvVar{{
				Name: cfg.ResticPasswordEnvName,
				ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{
					LocalObjectReference: corev1.LocalObjectReference{Name: secretName},
					Key:                  cfg.ResticPasswordEnvName,
				}},
			}}}},
		}}},
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(existing).Build()
	batchJob := &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Name: "check-demo", Namespace: "ns"}}
	called := false

	err := CreateOrUpdateJob(context.Background(), c, batchJob, func() error {
		called = true
		return nil
	})
	require.NoError(t, err)
	assert.False(t, called)

	secret := &corev1.Secret{}
	require.NoError(t, c.Get(context.Background(), client.ObjectKey{Namespace: "ns", Name: secretName}, secret))
	assert.Equal(t, []byte("repo-password"), secret.Data[cfg.ResticPasswordEnvName])
	require.Len(t, secret.OwnerReferences, 1)
	assert.Equal(t, "existing-uid", string(secret.OwnerReferences[0].UID))
}

func jobEnvByName(t *testing.T, env []corev1.EnvVar, name string) corev1.EnvVar {
	t.Helper()
	for _, item := range env {
		if item.Name == name {
			return item
		}
	}
	t.Fatalf("env var %q not found", name)
	return corev1.EnvVar{}
}
