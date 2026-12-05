package smoke_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestSmokeTerraformInit runs `pulumi install` for a program that sets the
// terraformInit runtime option and checks that Terraform accepts the working
// directory it writes: `terraform providers schema -json` and
// `terraform validate` work without `terraform init`.
func TestSmokeTerraformInit(t *testing.T) {
	t.Parallel()
	terraformBin := lookPath(t, "terraform")
	pulumiBin := lookPath(t, "pulumi")
	lookPath(t, "pulumi-language-hcl")

	base := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(base, "state"), 0o755))
	env := []string{
		"PULUMI_CONFIG_PASSPHRASE=test",
		"PULUMI_BACKEND_URL=file://" + filepath.Join(base, "state"),
		"PULUMI_HOME=" + seedPluginCache(t, "aws", "kubernetes", "random", "terraform-provider"),
	}

	moduleDir := filepath.Join(base, "guardedmodule")
	copyDir(t, filepath.Join("testdata", "component-hooks", "module"), moduleDir)
	projDir := filepath.Join(base, "project")
	copyDir(t, filepath.Join("testdata", "terraform-init"), projDir)
	// Pulumi.yaml sets `main`, so the Terraform files belong in this directory.
	progDir := filepath.Join(projDir, "program")

	mustRun(t, projDir, env, pulumiBin, "stack", "init", "dev")
	mustRun(t, projDir, env, pulumiBin, "package", "add", moduleDir)
	mustRun(t, projDir, env, pulumiBin, "install")

	require.FileExists(t, filepath.Join(progDir, ".terraform", "modules", "modules.json"))
	require.FileExists(t, filepath.Join(progDir, ".terraform.lock.hcl"))
	assert.NoFileExists(t, filepath.Join(projDir, ".terraform.lock.hcl"), "the files go to the main directory")

	// A repeated install must not change anything.
	lock, err := os.ReadFile(filepath.Join(progDir, ".terraform.lock.hcl"))
	require.NoError(t, err)
	mustRun(t, projDir, env, pulumiBin, "install")
	again, err := os.ReadFile(filepath.Join(progDir, ".terraform.lock.hcl"))
	require.NoError(t, err)
	assert.Equal(t, string(lock), string(again), "the lock file must be reproducible")

	out, err := runCapture(progDir, env, terraformBin, "providers", "schema", "-json")
	require.NoError(t, err, "terraform providers schema -json failed:\n%s", out)
	var schemas struct {
		ProviderSchemas map[string]struct {
			ResourceSchemas   map[string]json.RawMessage `json:"resource_schemas"`
			DataSourceSchemas map[string]struct {
				Block struct {
					Attributes map[string]json.RawMessage `json:"attributes"`
					BlockTypes map[string]json.RawMessage `json:"block_types"`
				} `json:"block"`
			} `json:"data_source_schemas"`
		} `json:"provider_schemas"`
	}
	require.NoError(t, json.Unmarshal([]byte(out), &schemas))
	for _, addr := range []string{
		"registry.terraform.io/hashicorp/aws",
		"registry.terraform.io/hashicorp/pulumi",
		"registry.terraform.io/hashicorp/random",
		"registry.terraform.io/pulumi/aws",
		"registry.terraform.io/pulumi/guardedmodule",
		"registry.terraform.io/pulumi/kubernetes",
	} {
		assert.Contains(t, schemas.ProviderSchemas, addr)
	}
	// The first install already downloaded the Terraform providers.
	assert.NotEmpty(t, schemas.ProviderSchemas["registry.terraform.io/hashicorp/random"].ResourceSchemas)
	assert.NotEmpty(t, schemas.ProviderSchemas["registry.terraform.io/hashicorp/aws"].ResourceSchemas)
	assert.Contains(t, schemas.ProviderSchemas["registry.terraform.io/hashicorp/pulumi"].ResourceSchemas,
		"pulumi_stack_reference")
	doc := schemas.ProviderSchemas["registry.terraform.io/pulumi/aws"].DataSourceSchemas["aws_iam_policy_document"]
	assert.Contains(t, doc.Block.BlockTypes, "statement", "Pulumi HCL reads bridged types in Terraform layout")
	assert.NotContains(t, doc.Block.Attributes, "statements")

	out, err = runCapture(progDir, env, terraformBin, "validate")
	require.NoError(t, err, "terraform validate failed:\n%s", out)
}
