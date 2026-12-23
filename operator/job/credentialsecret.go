package job

import (
	"context"
	"crypto/sha256"
	"fmt"

	"github.com/k8up-io/k8up/v2/operator/cfg"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/rand"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
)

// CredentialSecretAnnotation stores the name of the Job's credential Secret.
const CredentialSecretAnnotation = "k8up.io/credential-secret"

// rewriteGlobalCredentialEnv replaces literal global credentials with secretKeyRef entries.
func rewriteGlobalCredentialEnv(env []corev1.EnvVar, secretName string) ([]corev1.EnvVar, map[string][]byte) {
	secretData := map[string][]byte{}
	newEnv := make([]corev1.EnvVar, 0, len(env))

	for _, e := range env {
		if isGlobalCredentialEnv(e.Name) && e.ValueFrom == nil && e.Value != "" {
			secretData[e.Name] = []byte(e.Value)
			newEnv = append(newEnv, corev1.EnvVar{
				Name: e.Name,
				ValueFrom: &corev1.EnvVarSource{
					SecretKeyRef: &corev1.SecretKeySelector{
						Key: e.Name,
						LocalObjectReference: corev1.LocalObjectReference{
							Name: secretName,
						},
					},
				},
			})
			continue
		}
		newEnv = append(newEnv, e)
	}

	return newEnv, secretData
}

// credentialSecretName returns a unique Secret name for a Job.
func credentialSecretName(jobName, suffix string) string {
	sum := sha256.Sum256([]byte(jobName))

	return fmt.Sprintf("k8up-cred-%x-%s", sum[:8], suffix)
}

// newCredentialSecretName adds a random suffix to a Job's Secret name.
func newCredentialSecretName(jobName string) string {
	suffix := rand.String(5)

	return credentialSecretName(jobName, suffix)
}

// isGlobalCredentialEnv reports whether name is a global credential env var.
func isGlobalCredentialEnv(name string) bool {
	switch name {
	case cfg.ResticPasswordEnvName:
		return true
	case cfg.AwsAccessKeyIDEnvName:
		return true
	case cfg.AwsSecretAccessKeyEnvName:
		return true
	case cfg.RestoreS3AccessKeyIDEnvName:
		return true
	case cfg.RestoreS3SecretAccessKeyEnvName:
		return true
	default:
		return false
	}
}

// PrepareCredentialEnv rewrites literal global credentials into secretKeyRef entries.
func PrepareCredentialEnv(batchJob *batchv1.Job, env []corev1.EnvVar) []corev1.EnvVar {
	hasGlobalEnvs := false
	for _, e := range env {
		if isGlobalCredentialEnv(e.Name) && e.Value != "" && e.ValueFrom == nil {
			hasGlobalEnvs = true
			break
		}
	}
	if !hasGlobalEnvs {
		return env
	}

	if batchJob.Annotations == nil {
		batchJob.Annotations = map[string]string{}
	}
	secretName := batchJob.Annotations[CredentialSecretAnnotation]
	if secretName == "" {
		secretName = newCredentialSecretName(batchJob.Name)
		batchJob.Annotations[CredentialSecretAnnotation] = secretName
	}

	rewritten, _ := rewriteGlobalCredentialEnv(env, secretName)
	return rewritten
}

// EnsureCredentialSecret creates the annotated Job Secret from current global credentials.
func EnsureCredentialSecret(ctx context.Context, c client.Client, batchJob *batchv1.Job) error {
	secretName := batchJob.GetAnnotations()[CredentialSecretAnnotation]
	if secretName == "" {
		return nil
	}

	keys := make([]string, 0)
	seen := map[string]bool{}
	containers := make([]corev1.Container, 0, len(batchJob.Spec.Template.Spec.Containers)+len(batchJob.Spec.Template.Spec.InitContainers))
	containers = append(containers, batchJob.Spec.Template.Spec.Containers...)
	containers = append(containers, batchJob.Spec.Template.Spec.InitContainers...)
	for _, container := range containers {
		for _, e := range container.Env {
			if e.ValueFrom == nil || e.ValueFrom.SecretKeyRef == nil || e.ValueFrom.SecretKeyRef.Name != secretName {
				continue
			}
			if seen[e.Name] {
				continue
			}
			seen[e.Name] = true
			keys = append(keys, e.Name)
		}
	}
	if len(keys) == 0 {
		return nil
	}

	data := map[string][]byte{}
	for _, key := range keys {
		value, ok := globalCredentialValue(key)
		if !ok {
			return fmt.Errorf("unsupported credential %q for job %s/%s", key, batchJob.Namespace, batchJob.Name)
		}
		if value == "" {
			return fmt.Errorf("global credential %s is empty for job %s/%s", key, batchJob.Namespace, batchJob.Name)
		}
		data[key] = []byte(value)
	}

	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: batchJob.GetNamespace(),
			Name:      secretName,
		},
		Type:      corev1.SecretTypeOpaque,
		Immutable: new(true),
		Data:      data,
	}

	if err := controllerutil.SetControllerReference(batchJob, secret, c.Scheme(), controllerutil.WithBlockOwnerDeletion(false)); err != nil {
		return fmt.Errorf("setting ownerref on credential secret for job %s/%s: %w", batchJob.Namespace, batchJob.Name, err)
	}

	if err := c.Create(ctx, secret); err != nil {
		if !errors.IsAlreadyExists(err) {
			return fmt.Errorf("creating credential secret for job %s/%s: %w", batchJob.Namespace, batchJob.Name, err)
		}
	}

	return nil
}

// globalCredentialValue returns the current global value for a credential env name.
func globalCredentialValue(name string) (string, bool) {
	switch name {
	case cfg.ResticPasswordEnvName:
		return cfg.Config.GlobalRepoPassword, true
	case cfg.AwsAccessKeyIDEnvName:
		return cfg.Config.GlobalAccessKey, true
	case cfg.AwsSecretAccessKeyEnvName:
		return cfg.Config.GlobalSecretAccessKey, true
	case cfg.RestoreS3AccessKeyIDEnvName:
		return cfg.Config.GlobalRestoreS3AccessKey, true
	case cfg.RestoreS3SecretAccessKeyEnvName:
		return cfg.Config.GlobalRestoreS3SecretAccessKey, true
	default:
		return "", false
	}
}
