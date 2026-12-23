package v1

import (
	"context"
	"fmt"
	"reflect"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/k8up-io/k8up/v2/operator/cfg"
)

type (
	// Backend allows configuring several backend implementations.
	// It is expected that users only configure one storage type.
	Backend struct {
		// RepoPasswordSecretRef references a secret key to look up the restic repository password
		RepoPasswordSecretRef *corev1.SecretKeySelector `json:"repoPasswordSecretRef,omitempty"`
		// EnvFrom adds all environment variables from a an external source to the Restic job.
		EnvFrom []corev1.EnvFromSource `json:"envFrom,omitempty"`
		Local   *LocalSpec             `json:"local,omitempty"`
		S3      *S3Spec                `json:"s3,omitempty"`
		GCS     *GCSSpec               `json:"gcs,omitempty"`
		Azure   *AzureSpec             `json:"azure,omitempty"`
		Swift   *SwiftSpec             `json:"swift,omitempty"`
		B2      *B2Spec                `json:"b2,omitempty"`
		Rest    *RestServerSpec        `json:"rest,omitempty"`

		TLSOptions   *TLSOptions           `json:"tlsOptions,omitempty"`
		VolumeMounts *[]corev1.VolumeMount `json:"volumeMounts,omitempty"`
	}

	// +k8s:deepcopy-gen=false

	// BackendInterface represents a Backend for internal use.
	BackendInterface interface {
		fmt.Stringer
		EnvVars(vars map[string]*corev1.EnvVarSource) map[string]*corev1.EnvVarSource
	}
)

// GetCredentialEnv will return a map containing the credentials for the given backend.
func (in *Backend) GetCredentialEnv() map[string]*corev1.EnvVarSource {
	vars := make(map[string]*corev1.EnvVarSource)

	if in.RepoPasswordSecretRef != nil {
		vars[cfg.ResticPasswordEnvName] = &corev1.EnvVarSource{
			SecretKeyRef: in.RepoPasswordSecretRef,
		}
	}

	for _, backend := range in.getSupportedBackends() {
		if IsNil(backend) {
			continue
		}
		return backend.EnvVars(vars)
	}

	return nil
}

// String returns the string representation of the repository. If no repo is
// defined it'll return empty string.
func (in *Backend) String() string {
	for _, backend := range in.getSupportedBackends() {
		if IsNil(backend) {
			continue
		}
		return backend.String()
	}
	return ""
}

// ResolveSecretRefs resolves Secret-backed repository fields in place.
func (in *Backend) ResolveSecretRefs(ctx context.Context, reader client.Reader, namespace, secretName string) error {
	if in == nil || in.S3 == nil {
		return nil
	}
	return in.S3.ResolveSecretRefs(ctx, reader, namespace, secretName)
}

// IsBackendEqualTo returns true if the restic repository string is equal to the other's string.
// If other is nil, it returns false.
func (in *Backend) IsBackendEqualTo(other *Backend) bool {
	if other == nil {
		return false
	}
	return in.String() == other.String()
}

func (in *Backend) getSupportedBackends() []BackendInterface {
	return []BackendInterface{in.Azure, in.B2, in.GCS, in.Local, in.Rest, in.S3, in.Swift}
}

// IsNil returns true if the given value is nil using reflect.
func IsNil(v interface{}) bool {
	// Unfortunately "v == nil" doesn't work with Interfaces, since they are tuples containing type and value.
	return v == nil || (reflect.ValueOf(v).Kind() == reflect.Pointer && reflect.ValueOf(v).IsNil())
}

func addEnvVarFromSecret(vars map[string]*corev1.EnvVarSource, key string, ref *corev1.SecretKeySelector) {
	if ref != nil {
		vars[key] = &corev1.EnvVarSource{
			SecretKeyRef: ref,
		}
	}
}

func secretValue(secret *corev1.Secret, key, field string) (string, error) {
	value, ok := secret.Data[key]
	if !ok {
		return "", fmt.Errorf("secret %s/%s has no key %q for %s", secret.Namespace, secret.Name, key, field)
	}
	return string(value), nil
}

type LocalSpec struct {
	MountPath string `json:"mountPath,omitempty"`
}

// EnvVars returns the env vars for this backend.
func (in *LocalSpec) EnvVars(vars map[string]*corev1.EnvVarSource) map[string]*corev1.EnvVarSource {
	return vars
}

// String returns the mountpath.
func (in *LocalSpec) String() string {
	return in.MountPath
}

type S3Spec struct {
	Endpoint                 string                    `json:"endpoint,omitempty"`
	EndpointSecretKey        string                    `json:"endpointSecretKey,omitempty"`
	Bucket                   string                    `json:"bucket,omitempty"`
	BucketSecretKey          string                    `json:"bucketSecretKey,omitempty"`
	Path                     string                    `json:"path,omitempty"`
	AccessKeyIDSecretRef     *corev1.SecretKeySelector `json:"accessKeyIDSecretRef,omitempty"`
	SecretAccessKeySecretRef *corev1.SecretKeySelector `json:"secretAccessKeySecretRef,omitempty"`
}

// ResolveSecretRefs replaces configured endpoint and bucket Secret references
// with their values before the repository string is used to create a Job.
func (in *S3Spec) ResolveSecretRefs(ctx context.Context, reader client.Reader, namespace, secretName string) error {
	if in == nil || (in.EndpointSecretKey == "" && in.BucketSecretKey == "") {
		return nil
	}

	secret := &corev1.Secret{}
	if err := reader.Get(ctx, client.ObjectKey{Namespace: namespace, Name: secretName}, secret); err != nil {
		return fmt.Errorf("get repository Secret %s/%s: %w", namespace, secretName, err)
	}

	endpoint := in.Endpoint
	if in.EndpointSecretKey != "" {
		var err error
		endpoint, err = secretValue(secret, in.EndpointSecretKey, "S3 endpoint")
		if err != nil {
			return err
		}
	}
	bucket := in.Bucket
	if in.BucketSecretKey != "" {
		var err error
		bucket, err = secretValue(secret, in.BucketSecretKey, "S3 bucket")
		if err != nil {
			return err
		}
	}

	in.Endpoint = endpoint
	in.Bucket = bucket
	return nil
}

// EnvVars returns the env vars for this backend.
func (in *S3Spec) EnvVars(vars map[string]*corev1.EnvVarSource) map[string]*corev1.EnvVarSource {
	addEnvVarFromSecret(vars, cfg.AwsAccessKeyIDEnvName, in.AccessKeyIDSecretRef)
	addEnvVarFromSecret(vars, cfg.AwsSecretAccessKeyEnvName, in.SecretAccessKeySecretRef)
	return vars
}

// String returns "s3:endpoint/bucket", followed by "/path" if a path is set.
// If endpoint or bucket are empty, it uses their global setting accordingly.
func (in *S3Spec) String() string {
	endpoint := cfg.Config.GlobalS3Endpoint
	if in.Endpoint != "" {
		endpoint = in.Endpoint
	}
	endpoint = strings.TrimRight(endpoint, "/")

	bucket := cfg.Config.GlobalS3Bucket
	if in.Bucket != "" {
		bucket = in.Bucket
	}

	repository := fmt.Sprintf("s3:%v/%v", endpoint, bucket)
	if path := strings.Trim(in.Path, "/"); path != "" {
		repository += "/" + path
	}
	return repository
}

// RestoreEnvVars returns the env vars for this backend when using Restore jobs.
func (in *S3Spec) RestoreEnvVars() map[string]*corev1.EnvVar {
	if in == nil {
		return nil
	}
	vars := make(map[string]*corev1.EnvVar)
	if in.AccessKeyIDSecretRef != nil {
		vars[cfg.RestoreS3AccessKeyIDEnvName] = &corev1.EnvVar{
			ValueFrom: &corev1.EnvVarSource{
				SecretKeyRef: in.AccessKeyIDSecretRef,
			},
		}
	} else {
		vars[cfg.RestoreS3AccessKeyIDEnvName] = &corev1.EnvVar{
			Value: cfg.Config.GlobalRestoreS3AccessKey,
		}
	}

	if in.SecretAccessKeySecretRef != nil {
		vars[cfg.RestoreS3SecretAccessKeyEnvName] = &corev1.EnvVar{
			ValueFrom: &corev1.EnvVarSource{
				SecretKeyRef: in.SecretAccessKeySecretRef,
			},
		}
	} else {
		vars[cfg.RestoreS3SecretAccessKeyEnvName] = &corev1.EnvVar{
			Value: cfg.Config.GlobalRestoreS3SecretAccessKey,
		}
	}

	bucket := in.Bucket
	endpoint := in.Endpoint
	if bucket == "" {
		bucket = cfg.Config.GlobalRestoreS3Bucket
	}
	if endpoint == "" {
		endpoint = cfg.Config.GlobalRestoreS3Endpoint
	}

	restoreEndpoint := fmt.Sprintf("%v/%v", endpoint, bucket)
	if path := strings.Trim(in.Path, "/"); path != "" {
		restoreEndpoint += "/" + path
	}
	vars[cfg.RestoreS3EndpointEnvName] = &corev1.EnvVar{
		Value: restoreEndpoint,
	}

	return vars
}

type GCSSpec struct {
	Bucket string `json:"bucket,omitempty"`
	// Path is an optional path inside the bucket under which the repository is stored.
	Path                 string                    `json:"path,omitempty"`
	ProjectIDSecretRef   *corev1.SecretKeySelector `json:"projectIDSecretRef,omitempty"`
	AccessTokenSecretRef *corev1.SecretKeySelector `json:"accessTokenSecretRef,omitempty"`
}

// EnvVars returns the env vars for this backend.
func (in *GCSSpec) EnvVars(vars map[string]*corev1.EnvVarSource) map[string]*corev1.EnvVarSource {
	addEnvVarFromSecret(vars, cfg.GcsProjectIDEnvName, in.ProjectIDSecretRef)
	addEnvVarFromSecret(vars, cfg.GcsAccessTokenEnvName, in.AccessTokenSecretRef)
	return vars
}

// String returns "gs:bucket:/", followed by the path if a path is set.
func (in *GCSSpec) String() string {
	return fmt.Sprintf("gs:%s:/%s", in.Bucket, strings.Trim(in.Path, "/"))
}

type AzureSpec struct {
	Container            string                    `json:"container,omitempty"`
	Path                 string                    `json:"path,omitempty"`
	AccountNameSecretRef *corev1.SecretKeySelector `json:"accountNameSecretRef,omitempty"`
	AccountKeySecretRef  *corev1.SecretKeySelector `json:"accountKeySecretRef,omitempty"`
	// AccountSASSecretRef references a secret containing a shared access signature (SAS) token.
	// It can be used instead of AccountKeySecretRef to limit access to the backup container.
	AccountSASSecretRef *corev1.SecretKeySelector `json:"accountSASSecretRef,omitempty"`
}

// EnvVars returns the env vars for this backend.
func (in *AzureSpec) EnvVars(vars map[string]*corev1.EnvVarSource) map[string]*corev1.EnvVarSource {
	addEnvVarFromSecret(vars, cfg.AzureAccountKeyEnvName, in.AccountKeySecretRef)
	addEnvVarFromSecret(vars, cfg.AzureAccountSASEnvName, in.AccountSASSecretRef)
	addEnvVarFromSecret(vars, cfg.AzureAccountEnvName, in.AccountNameSecretRef)
	return vars
}

// String returns "azure:container:path"
// If Path is empty, the default value "/" will be used as path
func (in *AzureSpec) String() string {
	path := "/"
	if in.Path != "" {
		path = in.Path
	}
	return fmt.Sprintf("azure:%s:%s", in.Container, path)
}

type SwiftSpec struct {
	Container string `json:"container,omitempty"`
	Path      string `json:"path,omitempty"`
}

// EnvVars returns the env vars for this backend.
func (in *SwiftSpec) EnvVars(vars map[string]*corev1.EnvVarSource) map[string]*corev1.EnvVarSource {
	return vars
}

// String returns "swift:container:path"
func (in *SwiftSpec) String() string {
	return fmt.Sprintf("swift:%s:%s", in.Container, in.Path)
}

type B2Spec struct {
	Bucket              string                    `json:"bucket,omitempty"`
	Path                string                    `json:"path,omitempty"`
	AccountIDSecretRef  *corev1.SecretKeySelector `json:"accountIDSecretRef,omitempty"`
	AccountKeySecretRef *corev1.SecretKeySelector `json:"accountKeySecretRef,omitempty"`
}

// EnvVars returns the env vars for this backend.
func (in *B2Spec) EnvVars(vars map[string]*corev1.EnvVarSource) map[string]*corev1.EnvVarSource {
	addEnvVarFromSecret(vars, cfg.B2AccountIDEnvName, in.AccountIDSecretRef)
	addEnvVarFromSecret(vars, cfg.B2AccountKeyEnvName, in.AccountKeySecretRef)
	return vars
}

// String returns "b2:bucket:path"
func (in *B2Spec) String() string {
	return fmt.Sprintf("b2:%s:%s", in.Bucket, in.Path)
}

type RestServerSpec struct {
	URL               string                    `json:"url,omitempty"`
	UserSecretRef     *corev1.SecretKeySelector `json:"userSecretRef,omitempty"`
	PasswordSecretReg *corev1.SecretKeySelector `json:"passwordSecretReg,omitempty"`
}

// EnvVars returns the env vars for this backend.
func (in *RestServerSpec) EnvVars(vars map[string]*corev1.EnvVarSource) map[string]*corev1.EnvVarSource {
	addEnvVarFromSecret(vars, cfg.RestPasswordEnvName, in.PasswordSecretReg)
	addEnvVarFromSecret(vars, cfg.RestUserEnvName, in.UserSecretRef)
	return vars
}

// String returns "rest:URL".
// The credentials are not part of the URL: restic reads them from the
// RESTIC_REST_USERNAME and RESTIC_REST_PASSWORD environment variables (see EnvVars),
// so they don't show up in logs or Snapshot resources.
func (in *RestServerSpec) String() string {
	return "rest:" + in.URL
}

type TLSOptions struct {
	CACert     string `json:"caCert,omitempty"`
	ClientCert string `json:"clientCert,omitempty"`
	ClientKey  string `json:"clientKey,omitempty"`
}
