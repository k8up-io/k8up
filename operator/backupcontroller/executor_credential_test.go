package backupcontroller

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

func TestBackupExecutor_StartBackupCreatesSecretPerJob(t *testing.T) {
	oldConfig := cfg.Config
	t.Cleanup(func() { cfg.Config = oldConfig })
	cfg.Config = &cfg.Configuration{
		GlobalRepoPassword:      "repo-password",
		GlobalAccessKey:         "access-id",
		EnableRelaxedScheduling: true,
		BackupAnnotation:        "k8up.io/backup",
		PodVarDir:               "/tmp",
	}
	scheme := runtime.NewScheme()
	require.NoError(t, clientgoscheme.AddToScheme(scheme))
	require.NoError(t, k8upv1.AddToScheme(scheme))
	backup := &k8upv1.Backup{ObjectMeta: metav1.ObjectMeta{Name: "nightly", Namespace: "ns", UID: "backup-uid"}}
	pvc := func(name string) *corev1.PersistentVolumeClaim {
		return &corev1.PersistentVolumeClaim{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "ns"},
			Spec: corev1.PersistentVolumeClaimSpec{
				AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteMany},
			},
			Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound},
		}
	}
	c := fake.NewClientBuilder().
		WithScheme(scheme).
		WithStatusSubresource(&k8upv1.Backup{}).
		WithObjects(backup, pvc("data-a"), pvc("data-b")).
		Build()
	exec := NewBackupExecutor(job.NewConfig(c, backup, "s3:endpoint/bucket"))

	require.NoError(t, exec.startBackup(context.Background()))

	jobs := &batchv1.JobList{}
	require.NoError(t, c.List(context.Background(), jobs, client.InNamespace("ns")))
	require.Len(t, jobs.Items, 2)
	secrets := &corev1.SecretList{}
	require.NoError(t, c.List(context.Background(), secrets, client.InNamespace("ns")))
	require.Len(t, secrets.Items, 2)
	secretNames := map[string]bool{}
	for _, secret := range secrets.Items {
		assert.Equal(t, []byte("repo-password"), secret.Data[cfg.ResticPasswordEnvName])
		secretNames[secret.Name] = true
	}
	for _, batchJob := range jobs.Items {
		secretName := batchJob.Annotations[job.CredentialSecretAnnotation]
		assert.True(t, secretNames[secretName])
		env := backupEnvByName(t, batchJob.Spec.Template.Spec.Containers[0].Env, cfg.ResticPasswordEnvName)
		assert.Empty(t, env.Value)
		require.NotNil(t, env.ValueFrom)
		require.NotNil(t, env.ValueFrom.SecretKeyRef)
		assert.Equal(t, secretName, env.ValueFrom.SecretKeyRef.Name)
	}
}

func backupEnvByName(t *testing.T, env []corev1.EnvVar, name string) corev1.EnvVar {
	t.Helper()
	for _, item := range env {
		if item.Name == name {
			return item
		}
	}
	t.Fatalf("env var %q not found", name)
	return corev1.EnvVar{}
}
