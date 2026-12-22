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

func TestBackupReconciler_ReconcileJobStatusDoesNotBlockWhenCredentialRepairFails(t *testing.T) {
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
			UID:         "job-uid",
			Labels:      map[string]string{k8upv1.LabelK8upOwnedBy: "backup_backup"},
			Annotations: map[string]string{job.CredentialSecretAnnotation: secretName},
		},
		Spec: batchv1.JobSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
			Containers: []corev1.Container{{Env: []corev1.EnvVar{{
				Name: cfg.ResticPasswordEnvName,
				ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{
					LocalObjectReference: corev1.LocalObjectReference{Name: secretName},
					Key:                  cfg.ResticPasswordEnvName,
				}},
			}}}},
		}}},
	}
	c := fake.NewClientBuilder().
		WithScheme(scheme).
		WithStatusSubresource(&k8upv1.Backup{}).
		WithObjects(backup, jobObj).
		Build()
	r := &BackupReconciler{Kube: c}

	err := r.ReconcileJobStatus(context.Background(), backup)

	require.NoError(t, err)
	updated := &k8upv1.Backup{}
	require.NoError(t, c.Get(context.Background(), client.ObjectKeyFromObject(backup), updated))
	assert.True(t, updated.Status.HasStarted())
}

func TestBackupReconciler_ReconcileJobStatusEnsuresCredentialSecret(t *testing.T) {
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
			UID:         "job-uid",
			Labels:      map[string]string{k8upv1.LabelK8upOwnedBy: "backup_backup"},
			Annotations: map[string]string{job.CredentialSecretAnnotation: secretName},
		},
		Spec: batchv1.JobSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
			Containers: []corev1.Container{{Env: []corev1.EnvVar{{
				Name: cfg.ResticPasswordEnvName,
				ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{
					LocalObjectReference: corev1.LocalObjectReference{Name: secretName},
					Key:                  cfg.ResticPasswordEnvName,
				}},
			}}}},
		}}},
	}
	c := fake.NewClientBuilder().
		WithScheme(scheme).
		WithStatusSubresource(&k8upv1.Backup{}).
		WithObjects(backup, jobObj).
		Build()
	r := &BackupReconciler{Kube: c}

	err := r.ReconcileJobStatus(context.Background(), backup)

	require.NoError(t, err)
	secret := &corev1.Secret{}
	require.NoError(t, c.Get(context.Background(), client.ObjectKey{Namespace: "ns", Name: secretName}, secret))
	assert.Equal(t, []byte("repo-password"), secret.Data[cfg.ResticPasswordEnvName])
}
