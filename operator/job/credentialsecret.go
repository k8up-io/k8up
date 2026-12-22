package job

import (
	"crypto/sha256"
	"fmt"

	"github.com/k8up-io/k8up/v2/operator/cfg"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/util/rand"
)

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
