package test

import (
	"slices"
	"strings"
	"testing"

	"github.com/gruntwork-io/terratest/modules/helm"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

var (
	tplRbac = []string{"templates/operator-clusterrole.yaml"}
)

func Test_RBAC_GivenDefaultSetting_WhenRenderTemplate_ThenRenderRbacWithReplacedValues(t *testing.T) {
	options := &helm.Options{
		//Logger: logger.Discard,
	}

	output := helm.RenderTemplate(t, options, helmChartPath, releaseName, tplRbac)

	docs := strings.Split(output, "\n---\n")
	assert.Len(t, docs, 1, "resources in file")

	for _, doc := range docs {
		obj := unstructured.Unstructured{}
		helm.UnmarshalK8SYaml(t, doc, &obj.Object)
		labels := obj.GetLabels()
		assert.Contains(t, labels, "app.kubernetes.io/name")
		assert.Contains(t, labels, "app.kubernetes.io/instance")
		assert.Contains(t, labels, "app.kubernetes.io/managed-by")
		assert.NotContains(t, labels, "app.kubernetes.io/version")

		name := obj.GetName()
		assert.Contains(t, name, strings.Join([]string{releaseName, chartName}, "-"))

	}
}

func Test_RBAC_GivenDefaultSetting_WhenRenderTemplate_ThenGrantOnlySecretCreateAndNamedGet(t *testing.T) {
	output := helm.RenderTemplate(t, &helm.Options{}, helmChartPath, releaseName, tplRbac)
	var role rbacv1.ClusterRole
	helm.UnmarshalK8SYaml(t, output, &role)

	createAll := false
	namedGet := false
	for _, rule := range role.Rules {
		if !slices.Contains(rule.Resources, "secrets") {
			continue
		}
		if slices.Contains(rule.Verbs, "create") && len(rule.ResourceNames) == 0 {
			createAll = true
		}
		if slices.Contains(rule.Verbs, "get") && slices.Contains(rule.ResourceNames, "k8up-repo") {
			namedGet = true
		}
		for _, verb := range rule.Verbs {
			if len(rule.ResourceNames) == 0 && verb != "create" {
				t.Errorf("unexpected cluster-wide secret verb %q", verb)
			}
		}
	}
	assert.True(t, createAll, "cluster-wide create on secrets is required")
	assert.True(t, namedGet, "named get on the repository secret must remain")
}

func Test_RBAC_GivenRbacDisabled_WhenRenderTemplate_ThenDontRenderRbacRules(t *testing.T) {
	options := &helm.Options{
		SetValues: map[string]string{
			"rbac.create": "false",
		},
	}

	_, err := helm.RenderTemplateE(t, options, helmChartPath, releaseName, tplRbac)
	require.Error(t, err)
}
