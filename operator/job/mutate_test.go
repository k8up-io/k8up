package job

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	k8upv1 "github.com/k8up-io/k8up/v2/api/v1"
)

func TestMutateBatchJob_ActiveDeadlineSeconds(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, clientgoscheme.AddToScheme(scheme))
	require.NoError(t, k8upv1.AddToScheme(scheme))

	podConfig := &k8upv1.PodConfig{
		ObjectMeta: metav1.ObjectMeta{Name: "short-deadline", Namespace: "ns"},
		Spec: k8upv1.PodConfigSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
			ActiveDeadlineSeconds: ptr.To[int64](60),
		}}},
	}

	tests := map[string]struct {
		deadline     *int64
		podConfigRef string
		wantJob      *int64
		wantPod      *int64
	}{
		"NoDeadline": {},
		"DeadlineSetOnJobAndPod": {
			deadline: ptr.To[int64](500),
			wantJob:  ptr.To[int64](500),
			wantPod:  ptr.To[int64](500),
		},
		"PodConfigOverridesPodDeadline": {
			deadline:     ptr.To[int64](500),
			podConfigRef: "short-deadline",
			wantJob:      ptr.To[int64](500),
			wantPod:      ptr.To[int64](60),
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(podConfig).Build()
			backup := &k8upv1.Backup{ObjectMeta: metav1.ObjectMeta{Name: "backup", Namespace: "ns"}}
			backup.Spec.ActiveDeadlineSeconds = tc.deadline
			if tc.podConfigRef != "" {
				backup.Spec.PodConfigRef = &corev1.LocalObjectReference{Name: tc.podConfigRef}
			}
			batchJob := &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Name: "backup", Namespace: "ns"}}

			err := MutateBatchJob(context.Background(), batchJob, backup, NewConfig(c, backup, "s3:endpoint/bucket"), c)
			require.NoError(t, err)

			assert.Equal(t, ptrValue(tc.wantJob), ptrValue(batchJob.Spec.ActiveDeadlineSeconds), "job deadline")
			assert.Equal(t, ptrValue(tc.wantPod), ptrValue(batchJob.Spec.Template.Spec.ActiveDeadlineSeconds), "pod deadline")
			assert.Equal(t, ptrValue(tc.deadline), ptrValue(backup.Spec.ActiveDeadlineSeconds), "backup spec must not change")
		})
	}
}

// ptrValue makes failures print the deadline instead of a pointer address.
func ptrValue(p *int64) any {
	if p == nil {
		return nil
	}
	return *p
}

func TestMutateBatchJob_PodConfigContainerKeepsResources(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, clientgoscheme.AddToScheme(scheme))
	require.NoError(t, k8upv1.AddToScheme(scheme))

	generated := corev1.ResourceRequirements{Requests: corev1.ResourceList{
		corev1.ResourceCPU: resource.MustParse("50m"),
	}}
	own := corev1.ResourceRequirements{Limits: corev1.ResourceList{
		corev1.ResourceMemory: resource.MustParse("1Gi"),
	}}

	tests := map[string]struct {
		container corev1.Container
		want      corev1.ResourceRequirements
	}{
		"ContainerWithoutResourcesKeepsGenerated": {
			container: corev1.Container{Name: "k8up"},
			want:      generated,
		},
		"ContainerResourcesWin": {
			container: corev1.Container{Name: "k8up", Resources: own},
			want:      own,
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			podConfig := &k8upv1.PodConfig{
				ObjectMeta: metav1.ObjectMeta{Name: "pinned", Namespace: "ns"},
				Spec: k8upv1.PodConfigSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
					NodeSelector: map[string]string{"storage": "true"},
					Containers:   []corev1.Container{tc.container},
				}}},
			}
			c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(podConfig).Build()
			backup := &k8upv1.Backup{ObjectMeta: metav1.ObjectMeta{Name: "backup", Namespace: "ns"}}
			backup.Spec.Resources = generated
			backup.Spec.PodConfigRef = &corev1.LocalObjectReference{Name: "pinned"}
			batchJob := &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Name: "backup", Namespace: "ns"}}

			err := MutateBatchJob(context.Background(), batchJob, backup, NewConfig(c, backup, "s3:endpoint/bucket"), c)
			require.NoError(t, err)

			assert.Equal(t, tc.want, batchJob.Spec.Template.Spec.Containers[0].Resources)
			assert.Equal(t, map[string]string{"storage": "true"}, batchJob.Spec.Template.Spec.NodeSelector)
		})
	}
}
