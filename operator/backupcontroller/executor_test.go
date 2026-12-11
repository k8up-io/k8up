package backupcontroller

import (
	"context"
	"testing"

	k8upv1 "github.com/k8up-io/k8up/v2/api/v1"
	"github.com/k8up-io/k8up/v2/operator/job"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func Test_findNode(t *testing.T) {
	type args struct {
		pv  *corev1.PersistentVolume
		pvc corev1.PersistentVolumeClaim
	}
	tests := []struct {
		name string
		args args
		want string
	}{
		{
			name: "returns node when PV affinity is set",
			args: args{
				pv: &corev1.PersistentVolume{
					Spec: corev1.PersistentVolumeSpec{
						NodeAffinity: &corev1.VolumeNodeAffinity{
							Required: &corev1.NodeSelector{
								NodeSelectorTerms: []corev1.NodeSelectorTerm{
									{
										MatchExpressions: []corev1.NodeSelectorRequirement{
											{
												Key:      corev1.LabelHostname,
												Operator: corev1.NodeSelectorOpIn,
												Values:   []string{"node-a"},
											},
										},
									},
								},
							},
						},
					},
				},
				pvc: corev1.PersistentVolumeClaim{},
			},
			want: "node-a",
		},
		{
			name: "returns empty string when wrong PV affinity operator is set",
			args: args{
				pv: &corev1.PersistentVolume{
					Spec: corev1.PersistentVolumeSpec{
						NodeAffinity: &corev1.VolumeNodeAffinity{
							Required: &corev1.NodeSelector{
								NodeSelectorTerms: []corev1.NodeSelectorTerm{
									{
										MatchExpressions: []corev1.NodeSelectorRequirement{
											{
												Key:      corev1.LabelHostname,
												Operator: corev1.NodeSelectorOpExists,
												Values:   []string{"node-a"},
											},
										},
									},
								},
							},
						},
					},
				},
				pvc: corev1.PersistentVolumeClaim{},
			},
			want: "",
		},
		{
			name: "returns empty string when wrong PV affinity key is set",
			args: args{
				pv: &corev1.PersistentVolume{
					Spec: corev1.PersistentVolumeSpec{
						NodeAffinity: &corev1.VolumeNodeAffinity{
							Required: &corev1.NodeSelector{
								NodeSelectorTerms: []corev1.NodeSelectorTerm{
									{
										MatchExpressions: []corev1.NodeSelectorRequirement{
											{
												Key:      "hostname",
												Operator: corev1.NodeSelectorOpIn,
												Values:   []string{"node-a"},
											},
										},
									},
								},
							},
						},
					},
				},
				pvc: corev1.PersistentVolumeClaim{},
			},
			want: "",
		},
		{
			name: "returns node when no affinity is set but annotation on PVC",
			args: args{
				pv: &corev1.PersistentVolume{},
				pvc: corev1.PersistentVolumeClaim{
					ObjectMeta: metav1.ObjectMeta{
						Annotations: map[string]string{k8upv1.AnnotationK8upHostname: "node-a"},
					},
				},
			},
			want: "node-a",
		},
		{
			name: "returns empty string when no affinity is set and invalid annotation on PVC",
			args: args{
				pv: &corev1.PersistentVolume{},
				pvc: corev1.PersistentVolumeClaim{
					ObjectMeta: metav1.ObjectMeta{
						Annotations: map[string]string{"hostname": "node-a"},
					},
				},
			},
			want: "",
		},
		{
			name: "returns empty string if neither affinity nor annotation is set",
			args: args{
				pv:  &corev1.PersistentVolume{},
				pvc: corev1.PersistentVolumeClaim{},
			},
			want: "",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equalf(t, tt.want, findNode(tt.args.pv, tt.args.pvc), "findNode(%v, %v)", tt.args.pv, tt.args.pvc)
		})
	}
}

func Test_listAndFilterPVCs_skipsTerminatingPVCs(t *testing.T) {
	pvc := func(name string, terminating bool) *corev1.PersistentVolumeClaim {
		p := &corev1.PersistentVolumeClaim{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "ns", Annotations: map[string]string{"k8up.io/backup": "true"}},
			Spec:       corev1.PersistentVolumeClaimSpec{AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteMany}},
			Status:     corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound},
		}
		if terminating {
			now := metav1.Now()
			p.DeletionTimestamp = &now
			p.Finalizers = []string{"kubernetes.io/pvc-protection"}
		}
		return p
	}
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(pvc("live", false), pvc("deleted", true)).Build()
	backup := &k8upv1.Backup{ObjectMeta: metav1.ObjectMeta{Name: "b", Namespace: "ns"}}
	b := NewBackupExecutor(job.Config{Client: c, Obj: backup})

	items, err := b.listAndFilterPVCs(context.Background(), "k8up.io/backup")

	require.NoError(t, err)
	names := []string{}
	for _, i := range items {
		names = append(names, i.volume.Name)
	}
	assert.Equal(t, []string{"live"}, names)
}
