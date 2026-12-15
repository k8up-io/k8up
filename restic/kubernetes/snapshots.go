package kubernetes

import (
	"context"
	"strings"

	"github.com/go-logr/logr"
	k8upv1 "github.com/k8up-io/k8up/v2/api/v1"
	"github.com/k8up-io/k8up/v2/restic/dto"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// SyncSnapshotList will take a k8upv1.SnapshotList and apply them to the k8s cluster.
// It will remove any snapshots on the cluster that are not present in the list.
func SyncSnapshotList(ctx context.Context, list []dto.Snapshot, namespace, repository string, l logr.Logger) error {

	// The REST backend's repository URL carries the user and password: kept in the Snapshot objects,
	// it would show them to anyone who can read Snapshots, and a credential rotation would no longer
	// match the objects already there.
	repository = withoutCredentials(repository)
	newList := filterAndConvert(list, namespace, repository)
	oldList := &k8upv1.SnapshotList{}

	kube, err := NewTypedClient(l)
	if err != nil {
		return err
	}

	err = kube.List(ctx, oldList, &client.ListOptions{Namespace: namespace})
	if err != nil {
		return err
	}

	oldList = filterByRepo(oldList, repository)

	err = removeCredentials(ctx, oldList, repository, kube)
	if err != nil {
		return err
	}

	err = createNewSnapshots(ctx, newList, oldList, kube)
	if err != nil {
		return err
	}

	return deleteOldSnapshots(ctx, newList, oldList, kube)
}

// createNewSnapshots is a wrapper for the diff function to correctly pass the right order and function
func createNewSnapshots(ctx context.Context, newList, oldList *k8upv1.SnapshotList, kube client.Client) error {
	return diff(newList, oldList, func(snap k8upv1.Snapshot) error {
		// A concurrent backup pod may have created the same snapshot since we listed the cluster.
		return client.IgnoreAlreadyExists(kube.Create(ctx, &snap))
	})
}

// deleteOldSnapshots is a wrapper for the diff function to correctly pass the right order and function
func deleteOldSnapshots(ctx context.Context, newList, oldList *k8upv1.SnapshotList, kube client.Client) error {
	return diff(oldList, newList, func(snap k8upv1.Snapshot) error {
		return kube.Delete(ctx, &snap)
	})
}

// diff will execute a given function for each element that is in a but not b
// it assumes that both lists belong to the same namespace and repository
func diff(a, b *k8upv1.SnapshotList, diffFunc func(snap k8upv1.Snapshot) error) error {

	snapMap := listToMap(b)

	for _, snapshot := range a.Items {
		// Avoid pointer bug
		snapshot := &snapshot
		if _, ok := snapMap[*snapshot.Spec.ID]; !ok {
			err := diffFunc(*snapshot)
			if err != nil {
				return err
			}
		}
	}

	return nil

}

func listToMap(list *k8upv1.SnapshotList) map[string]bool {

	finalMap := map[string]bool{}

	for _, snap := range list.Items {
		finalMap[*snap.Spec.ID] = true
	}

	return finalMap
}

// filterAndConvert removes snapshots that don't belong to the same namespace
// and it converts them to the k8up snapshot CR.
func filterAndConvert(list []dto.Snapshot, namespace, repository string) *k8upv1.SnapshotList {

	finalList := &k8upv1.SnapshotList{Items: []k8upv1.Snapshot{}}

	for _, snapshot := range list {
		// Avoid pointer bug
		snapshot := snapshot

		// we don't want snapshots that belong to another namespace in here.
		if snapshot.Hostname != namespace {
			continue
		}

		finalList.Items = append(finalList.Items, k8upv1.Snapshot{
			ObjectMeta: metav1.ObjectMeta{
				Name:      snapshot.ID[:8],
				Namespace: namespace,
			},
			Spec: k8upv1.SnapshotSpec{
				ID:         &snapshot.ID,
				Date:       &metav1.Time{Time: snapshot.Time},
				Paths:      &snapshot.Paths,
				Repository: &repository,
			},
		})
	}

	return finalList
}

// filterByRepo will filter the list according to the given repository.
func filterByRepo(list *k8upv1.SnapshotList, repo string) *k8upv1.SnapshotList {
	filteredList := &k8upv1.SnapshotList{Items: []k8upv1.Snapshot{}}

	for _, snap := range list.Items {
		snap := snap
		if snap.Spec.Repository != nil && withoutCredentials(*snap.Spec.Repository) == repo {
			filteredList.Items = append(filteredList.Items, snap)
		}
	}

	return filteredList
}

// withoutCredentials removes the user info from a repository URL such as
// "rest:https://user:password@host/path", and returns other repositories unchanged.
func withoutCredentials(repo string) string {
	scheme, rest, ok := strings.Cut(repo, "://")
	if !ok {
		return repo
	}
	hostEnd := strings.Index(rest, "/")
	if hostEnd < 0 {
		hostEnd = len(rest)
	}
	at := strings.LastIndex(rest[:hostEnd], "@")
	if at < 0 {
		return repo
	}
	return scheme + "://" + rest[at+1:]
}

// removeCredentials updates the Snapshots that older versions stored with the credentials in their repository.
func removeCredentials(ctx context.Context, list *k8upv1.SnapshotList, repo string, kube client.Client) error {
	for i := range list.Items {
		snap := &list.Items[i]
		if *snap.Spec.Repository == repo {
			continue
		}
		snap.Spec.Repository = &repo
		if err := client.IgnoreNotFound(kube.Update(ctx, snap)); err != nil {
			return err
		}
	}
	return nil
}
