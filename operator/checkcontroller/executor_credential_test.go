package checkcontroller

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

	k8upv1 "github.com/k8up-io/k8up/v2/api/v1"
	"github.com/k8up-io/k8up/v2/operator/cfg"
	"github.com/k8up-io/k8up/v2/operator/job"
)

func TestCheckExecutor_ExecuteMovesGlobalCredentialsToSecret(t *testing.T) {
	oldConfig := cfg.Config
	t.Cleanup(func() { cfg.Config = oldConfig })
	cfg.Config = &cfg.Configuration{
		GlobalRepoPassword: "repo-password",
		GlobalAccessKey:    "access-id",
	}
	scheme := runtime.NewScheme()
	require.NoError(t, clientgoscheme.AddToScheme(scheme))
	require.NoError(t, k8upv1.AddToScheme(scheme))
	check := &k8upv1.Check{ObjectMeta: metav1.ObjectMeta{Name: "nightly", Namespace: "ns", UID: "check-uid"}}
	c := fake.NewClientBuilder().
		WithScheme(scheme).
		WithStatusSubresource(&k8upv1.Check{}).
		WithObjects(check).
		Build()
	exec := NewCheckExecutor(job.NewConfig(c, check, "s3:endpoint/bucket"))

	require.NoError(t, exec.Execute(context.Background()))

	batchJob := &batchv1.Job{}
	require.NoError(t, c.Get(context.Background(), client.ObjectKey{Namespace: "ns", Name: "check-nightly"}, batchJob))
	secretName := batchJob.Annotations[job.CredentialSecretAnnotation]
	require.NotEmpty(t, secretName)
	env := envByName(t, batchJob.Spec.Template.Spec.Containers[0].Env, cfg.ResticPasswordEnvName)
	assert.Empty(t, env.Value)
	require.NotNil(t, env.ValueFrom)
	require.NotNil(t, env.ValueFrom.SecretKeyRef)
	assert.Equal(t, secretName, env.ValueFrom.SecretKeyRef.Name)
	assert.Equal(t, cfg.ResticPasswordEnvName, env.ValueFrom.SecretKeyRef.Key)

	secret := &corev1.Secret{}
	require.NoError(t, c.Get(context.Background(), client.ObjectKey{Namespace: "ns", Name: secretName}, secret))
	assert.Equal(t, []byte("repo-password"), secret.Data[cfg.ResticPasswordEnvName])
	assert.Equal(t, []byte("access-id"), secret.Data[cfg.AwsAccessKeyIDEnvName])
}

func envByName(t *testing.T, env []corev1.EnvVar, name string) corev1.EnvVar {
	t.Helper()
	for _, item := range env {
		if item.Name == name {
			return item
		}
	}
	t.Fatalf("env var %q not found", name)
	return corev1.EnvVar{}
}
