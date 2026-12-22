package executor

import (
	"context"

	batchv1 "k8s.io/api/batch/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	"github.com/k8up-io/k8up/v2/operator/job"
)

// CreateOrUpdateJob creates or updates a Job and ensures its credential Secret.
func CreateOrUpdateJob(ctx context.Context, c client.Client, batchJob *batchv1.Job, mutate func() error) error {
	_, err := controllerutil.CreateOrUpdate(ctx, c, batchJob, func() error {
		if batchJob.UID != "" {
			return nil
		}
		if err := mutate(); err != nil {
			return err
		}
		if len(batchJob.Spec.Template.Spec.Containers) > 0 {
			container := &batchJob.Spec.Template.Spec.Containers[0]
			container.Env = job.PrepareCredentialEnv(batchJob, container.Env)
		}
		return nil
	})
	if err != nil {
		return err
	}
	return job.EnsureCredentialSecret(ctx, c, batchJob)
}
