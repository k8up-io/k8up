package kubernetes

import (
	"context"
	"net/url"
	"strings"

	"github.com/go-logr/logr"
	k8upv1 "github.com/k8up-io/k8up/v2/api/v1"
	"github.com/k8up-io/k8up/v2/restic/dto"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// resticBackendPrefixes are the restic repository prefixes of the backends k8up supports.
var resticBackendPrefixes = map[string]bool{
	"rest":  true,
	"s3":    true,
	"azure": true,
	"swift": true,
	"b2":    true,
	"gs":    true,
}

// sanitizeRepositoryURL removes credentials (the URL user info) from a restic
// repository string. For example, "rest:https://user:pass@host/path" becomes
// "rest:https://host/path".
// The credentials are removed rather than replaced by a placeholder, so a
// repository is always represented by the same string, no matter whether the
// credentials were given in the URL or via environment variables.
// Repository strings that don't contain a URL with an authority (local paths,
// "azure:container:/path", "b2:bucket:path", ...) are returned unchanged.
func sanitizeRepositoryURL(repo string) string {
	// Restic repository URLs have a scheme prefix like "rest:", "s3:", "azure:", etc.
	// Split off the restic prefix to parse the actual URL.
	prefix := ""
	rest := repo
	if candidate, after, found := strings.Cut(repo, ":"); found {
		// Check if it looks like a restic scheme (not a Windows drive letter or URL scheme)
		if resticBackendPrefixes[candidate] {
			prefix = candidate + ":"
			rest = after
		}
	}
	if !strings.Contains(rest, "://") {
		// No URL with an authority, so there's no user info to remove.
		return repo
	}

	parsed, err := url.Parse(rest)
	if err != nil {
		// Not a valid URL (e.g. an unescaped '%' in the password): still make
		// sure that nothing before the host ends up in the result.
		return prefix + stripUserInfo(rest)
	}
	if parsed.User == nil {
		return repo
	}
	parsed.User = nil
	return prefix + parsed.String()
}

// stripUserInfo removes everything up to the last '@' of the URL's authority.
// rawURL must contain "://".
func stripUserInfo(rawURL string) string {
	authorityStart := strings.Index(rawURL, "://") + len("://")
	authorityEnd := len(rawURL)
	if i := strings.IndexAny(rawURL[authorityStart:], "/?#"); i >= 0 {
		authorityEnd = authorityStart + i
	}
	at := strings.LastIndex(rawURL[authorityStart:authorityEnd], "@")
	if at < 0 {
		return rawURL
	}
	return rawURL[:authorityStart] + rawURL[authorityStart+at+1:]
}

// SyncSnapshotList will take a k8upv1.SnapshotList and apply them to the k8s cluster.
// It will remove any snapshots on the cluster that are not present in the list.
func SyncSnapshotList(ctx context.Context, list []dto.Snapshot, namespace, repository string, l logr.Logger) error {

	// Never store credentials in Snapshot resources, even if they were put into the repository URL.
	repository = sanitizeRepositoryURL(repository)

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

	err = removeCredentialsFromSnapshots(ctx, oldList, repository, kube)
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
// Repositories are compared without credentials, so snapshots that were
// stored with credentials in their repository URL still match.
func filterByRepo(list *k8upv1.SnapshotList, repo string) *k8upv1.SnapshotList {
	filteredList := &k8upv1.SnapshotList{Items: []k8upv1.Snapshot{}}

	repo = sanitizeRepositoryURL(repo)
	for _, snap := range list.Items {
		snap := snap
		if snap.Spec.Repository != nil && sanitizeRepositoryURL(*snap.Spec.Repository) == repo {
			filteredList.Items = append(filteredList.Items, snap)
		}
	}

	return filteredList
}

// removeCredentialsFromSnapshots sets the repository of the given existing
// snapshots to the sanitized repository if they still carry another
// representation of it, e.g. a REST repository URL that contains credentials.
func removeCredentialsFromSnapshots(ctx context.Context, list *k8upv1.SnapshotList, repository string, kube client.Client) error {
	for i := range list.Items {
		snap := &list.Items[i]
		if snap.Spec.Repository == nil || *snap.Spec.Repository == repository {
			continue
		}
		patch := client.MergeFrom(snap.DeepCopy())
		snap.Spec.Repository = &repository
		if err := kube.Patch(ctx, snap, patch); client.IgnoreNotFound(err) != nil {
			return err
		}
	}
	return nil
}
