// Copyright 2026, Pulumi Corporation.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package terraforminit

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/blang/semver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/pulumi/pulumi-hcl/pkg/hcl/parser"
	"github.com/pulumi/pulumi-terraform-bridge/v3/pkg/tfbridge"
	"github.com/pulumi/pulumi/pkg/v3/codegen/schema"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// noLoader refuses to load other packages; references into them become
// dynamic values, see localObject.
type noLoader struct{}

func (noLoader) LoadPackage(pkg string, _ *semver.Version) (*schema.Package, error) {
	return nil, fmt.Errorf("cannot load package %q", pkg)
}

func (noLoader) LoadPackageV2(_ context.Context, d *schema.PackageDescriptor) (*schema.Package, error) {
	return nil, fmt.Errorf("cannot load package %q", d.Name)
}

func importSpec(t *testing.T, specJSON string) *schema.Package {
	t.Helper()
	var spec schema.PackageSpec
	require.NoError(t, json.Unmarshal([]byte(specJSON), &spec))
	pkg, err := schema.ImportSpec(spec, nil, noLoader{}, schema.ValidationOptions{AllowDanglingReferences: true})
	require.NoError(t, err)
	return pkg
}

func attributes(block *tfprotov6.SchemaBlock) map[string]*tfprotov6.SchemaAttribute {
	m := map[string]*tfprotov6.SchemaAttribute{}
	for _, a := range block.Attributes {
		m[a.Name] = a
	}
	return m
}

func blockTypes(block *tfprotov6.SchemaBlock) map[string]*tfprotov6.SchemaNestedBlock {
	m := map[string]*tfprotov6.SchemaNestedBlock{}
	for _, b := range block.BlockTypes {
		m[b.TypeName] = b
	}
	return m
}

const testSpec = `{
  "name": "demo",
  "version": "1.0.0",
  "meta": {"moduleFormat": "(.*)(?:/[^/]*)"},
  "config": {"variables": {"apiToken": {"type": "string", "secret": true}}},
  "types": {
    "demo:ec2/Tag:Tag": {
      "type": "object",
      "properties": {"key": {"type": "string"}, "value": {"type": "string"}},
      "required": ["key"]
    },
    "demo:ec2/Mode:Mode": {"type": "string", "enum": [{"value": "a"}, {"value": "b"}]}
  },
  "resources": {
    "demo:ec2/instance:Instance": {
      "description": "An instance.",
      "inputProperties": {
        "instanceType": {"type": "string", "description": "The type."},
        "roleARN": {"type": "string"},
        "password": {"type": "string"},
        "tags": {"type": "array", "items": {"$ref": "#/types/demo:ec2/Tag:Tag"}},
        "mode": {"$ref": "#/types/demo:ec2/Mode:Mode"},
        "anything": {"$ref": "pulumi.json#/Any"}
      },
      "requiredInputs": ["instanceType"],
      "properties": {
        "instanceType": {"type": "string"},
        "roleARN": {"type": "string"},
        "tags": {"type": "array", "items": {"$ref": "#/types/demo:ec2/Tag:Tag"}},
        "mode": {"$ref": "#/types/demo:ec2/Mode:Mode"},
        "anything": {"$ref": "pulumi.json#/Any"},
        "arn": {"type": "string"}
      },
      "required": ["instanceType", "arn"]
    },
    "demo:index:ServiceRole": {"inputProperties": {"name": {"type": "string"}}}
  },
  "functions": {
    "demo:ec2/getAmi:getAmi": {
      "inputs": {"properties": {"owner": {"type": "string"}}, "required": ["owner"]},
      "outputs": {"properties": {"id": {"type": "string"}}}
    }
  }
}`

func TestConvertPackage(t *testing.T) {
	t.Parallel()
	resp, err := ConvertPackage(importSpec(t, testSpec), nil)
	require.NoError(t, err)

	t.Run("type names", func(t *testing.T) {
		t.Parallel()
		assert.Contains(t, resp.ResourceSchemas, "demo_ec2_instance")
		assert.Contains(t, resp.ResourceSchemas, "demo_service_role")
		assert.Len(t, resp.ResourceSchemas, 2)
		assert.Contains(t, resp.DataSourceSchemas, "demo_ec2_ami")
	})

	t.Run("attributes", func(t *testing.T) {
		t.Parallel()
		attrs := attributes(resp.ResourceSchemas["demo_ec2_instance"].Block)
		assert.Contains(t, attrs, "role_arn")
		assert.NotContains(t, attrs, "roleARN")

		it := attrs["instance_type"]
		assert.True(t, it.Required)
		assert.False(t, it.WriteOnly)
		assert.Equal(t, "The type.", it.Description)

		role := attrs["role_arn"]
		assert.True(t, role.Optional && role.Computed, "an input that is also an output is optional+computed")
		assert.False(t, role.WriteOnly)

		arn := attrs["arn"]
		assert.True(t, arn.Computed)
		assert.False(t, arn.Optional || arn.Required || arn.WriteOnly)

		pw := attrs["password"]
		assert.True(t, pw.Optional && pw.WriteOnly, "an input that is no output cannot be referenced")
		assert.False(t, pw.Computed)

		assert.Equal(t, tftypes.String, attrs["mode"].Type, "enums use their primitive type")
		assert.Equal(t, tftypes.DynamicPseudoType, attrs["anything"].Type)
	})

	t.Run("nested objects", func(t *testing.T) {
		t.Parallel()
		tags := attributes(resp.ResourceSchemas["demo_ec2_instance"].Block)["tags"]
		require.NotNil(t, tags.NestedType)
		assert.Equal(t, tfprotov6.SchemaObjectNestingModeList, tags.NestedType.Nesting)
		inner := map[string]*tfprotov6.SchemaAttribute{}
		for _, a := range tags.NestedType.Attributes {
			inner[a.Name] = a
		}
		assert.True(t, inner["key"].Required)
		assert.True(t, inner["value"].Optional)
	})

	t.Run("data source", func(t *testing.T) {
		t.Parallel()
		attrs := attributes(resp.DataSourceSchemas["demo_ec2_ami"].Block)
		assert.True(t, attrs["owner"].Required)
		assert.True(t, attrs["id"].Computed)
	})

	t.Run("provider config", func(t *testing.T) {
		t.Parallel()
		attrs := attributes(resp.Provider.Block)
		assert.True(t, attrs["api_token"].Optional)
		assert.True(t, attrs["api_token"].Sensitive)
	})
}

func TestDescriptionsKeepOnlyHCLExamples(t *testing.T) {
	t.Parallel()
	description := "A thing.\n{{% examples %}}\n## Example Usage\n{{% example %}}\n" +
		"```typescript\nconst t = 1;\n```\n" +
		"```hcl\nresource \"demo_thing\" \"t\" {}\n```\n" +
		"{{% /example %}}\n{{% /examples %}}"
	quoted, err := json.Marshal(description)
	require.NoError(t, err)
	pkg := importSpec(t, `{"name": "demo", "version": "1.0.0", "resources": {"demo:index:Thing": {
		"description": `+string(quoted)+`, "inputProperties": {"a": {"type": "string"}}}}}`)
	resp, err := ConvertPackage(pkg, nil)
	require.NoError(t, err)
	d := resp.ResourceSchemas["demo_thing"].Block.Description
	assert.Contains(t, d, "A thing.")
	assert.NotContains(t, d, "typescript")
	assert.Contains(t, d, "demo_thing")
}

func TestPulumiBlock(t *testing.T) {
	t.Parallel()
	resp, err := ConvertPackage(importSpec(t, testSpec), nil)
	require.NoError(t, err)

	for kind, s := range map[string]*tfprotov6.Schema{
		"resource": resp.ResourceSchemas["demo_ec2_instance"],
		"data":     resp.DataSourceSchemas["demo_ec2_ami"],
		"provider": resp.Provider,
	} {
		b := blockTypes(s.Block)["pulumi"]
		require.NotNil(t, b, kind)
		assert.Equal(t, tfprotov6.SchemaNestedBlockNestingModeSingle, b.Nesting)
		assert.Zero(t, b.MinItems, kind)
		assert.Zero(t, b.MaxItems, kind)

		var names []string
		for _, a := range b.Block.Attributes {
			names = append(names, a.Name)
			assert.True(t, a.Optional)
			assert.NotEmpty(t, a.Description)
			if a.Name == "aliases" {
				require.NotNil(t, a.NestedType)
				assert.Len(t, a.NestedType.Attributes, 6)
			}
		}
		assert.ElementsMatch(t, parser.PulumiOptionNames(kind), names, kind)
	}

	t.Run("skipped when a mapped type has a pulumi attribute", func(t *testing.T) {
		pkg := importSpec(t, `{"name": "demo", "version": "1.0.0", "resources": {"demo:index:Thing": {}}}`)
		resp, err := ConvertPackage(pkg, unmarshalMapping(t,
			`{"provider": {"resources": {"demo_thing": {"pulumi": {"type": 4, "optional": true}}}}}`))
		require.NoError(t, err)
		s := resp.ResourceSchemas["demo_thing"]
		assert.Contains(t, attributes(s.Block), "pulumi")
		assert.NotContains(t, blockTypes(s.Block), "pulumi")
	})
}

func TestNestingDepthLimit(t *testing.T) {
	t.Parallel()
	// Each level nests the next, ending in a recursive type.
	const levels = maxNestingDepth + 3
	var types []string
	for i := range levels {
		next := fmt.Sprintf(`"child": {"$ref": "#/types/demo:index:L%d"}`, i+1)
		if i == levels-1 {
			next = `"child": {"$ref": "#/types/demo:index:L0"}`
		}
		types = append(types, fmt.Sprintf(
			`"demo:index:L%d": {"type": "object", "properties": {"name": {"type": "string"}, %s}}`, i, next))
	}
	pkg := importSpec(t, `{"name": "demo", "version": "1.0.0",
		"types": {`+strings.Join(types, ",")+`},
		"resources": {"demo:index:Root": {"inputProperties": {"root": {"$ref": "#/types/demo:index:L0"}}}}}`)
	resp, err := ConvertPackage(pkg, nil)
	require.NoError(t, err)

	attr := attributes(resp.ResourceSchemas["demo_root"].Block)["root"]
	depth := 0
	for attr != nil && attr.NestedType != nil {
		depth++
		var next *tfprotov6.SchemaAttribute
		for _, a := range attr.NestedType.Attributes {
			if a.Name == "child" {
				next = a
			}
		}
		attr = next
	}
	assert.Equal(t, maxNestingDepth, depth)
	require.NotNil(t, attr)
	_, isObject := attr.Type.(tftypes.Object)
	assert.True(t, isObject || attr.Type.Is(tftypes.DynamicPseudoType),
		"below the limit objects are plain types, not nested attributes")
}

const mappingFixture = `{
  "provider": {
    "resources": {
      "demo_ec2_instance": {
        "ami": {"type": 4, "optional": true, "computed": true}
      }
    },
    "dataSources": {
      "demo_iam_policy_document": {
        "json": {"type": 4, "computed": true},
        "statement": {"type": 5, "optional": true, "element": {"resource": {
          "effect": {"type": 4, "optional": true},
          "actions": {"type": 5, "optional": true, "element": {"schema": {"type": 4}}}
        }}}
      }
    },
    "dataSourceTimeouts": {"demo_iam_policy_document": {"read": 30}}
  }
}`

// unmarshalMapping decodes the JSON of the Terraform bridge mapping.
func unmarshalMapping(t *testing.T, data string) *tfbridge.ProviderInfo {
	t.Helper()
	var m tfbridge.MarshallableProviderInfo
	require.NoError(t, json.Unmarshal([]byte(data), &m))
	return m.Unmarshal()
}

func TestConvertPackageWithMapping(t *testing.T) {
	t.Parallel()
	pkg := importSpec(t, `{"name": "demo", "version": "1.0.0", "meta": {"moduleFormat": "(.*)(?:/[^/]*)"},
		"resources": {"demo:ec2/instance:Instance": {"inputProperties": {"amiId": {"type": "string"}}}},
		"functions": {"demo:iam/getPolicyDocument:getPolicyDocument": {
			"inputs": {"properties": {"statements": {"type": "array", "items": {"type": "string"},
				"description": "Statements."}}},
			"outputs": {"properties": {"json": {"type": "string"}}}}}}`)
	resp, err := ConvertPackage(pkg, unmarshalMapping(t, mappingFixture))
	require.NoError(t, err)

	// The HCL name is also a Terraform type: Terraform layout.
	doc := resp.DataSourceSchemas["demo_iam_policy_document"]
	require.NotNil(t, doc)
	assert.NotContains(t, attributes(doc.Block), "statements")
	stmt := blockTypes(doc.Block)["statement"]
	require.NotNil(t, stmt)
	assert.Equal(t, tfprotov6.SchemaNestedBlockNestingModeList, stmt.Nesting)
	assert.Contains(t, attributes(stmt.Block), "effect")
	assert.Contains(t, attributes(doc.Block), "id")
	assert.Contains(t, blockTypes(doc.Block), "timeouts")
	assert.Contains(t, blockTypes(doc.Block), "pulumi")

	// Not a Terraform type: Pulumi layout.
	inst := resp.ResourceSchemas["demo_ec2_instance"]
	assert.Contains(t, attributes(inst.Block), "ami", "the mapping has the type under this name")

	resp, err = ConvertPackage(pkg, nil)
	require.NoError(t, err)
	assert.Contains(t, attributes(resp.DataSourceSchemas["demo_iam_policy_document"].Block), "statements")
	assert.Contains(t, attributes(resp.ResourceSchemas["demo_ec2_instance"].Block), "ami_id")
}

func TestExactVersion(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "1.2.3", exactVersion("1.2.3"))
	assert.Equal(t, "1.2.3", exactVersion("~> 1.0, = 1.2.3"))
	assert.Empty(t, exactVersion("~> 1.0, >= 1.2"))
	assert.Empty(t, exactVersion(""))
}

func TestLockedVersion(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "1.2.3", lockedVersion("1.2.3"))
	assert.Equal(t, fallbackVersion, lockedVersion("0.0.0"), "components report 0.0.0")
	assert.Equal(t, fallbackVersion, lockedVersion("0.0.0-dev"))
	assert.Equal(t, fallbackVersion, lockedVersion(""))
}

func TestLockFileContent(t *testing.T) {
	t.Parallel()
	content := lockFileContent([]installedProvider{
		{addr: providerAddr{terraformRegistryHost, "pulumi", "aws"}, version: "7.1.0"},
		{addr: providerAddr{terraformRegistryHost, "hashicorp", "random"}, version: "3.0.0"},
	})
	assert.Less(t, strings.Index(content, "hashicorp/random"), strings.Index(content, "pulumi/aws"))
	assert.Contains(t, content, `version = "7.1.0"`)
	assert.NotContains(t, content, "hashes =")
	assert.NotContains(t, content, "constraints")
}

func TestReleaseVersion(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "0.20.4", releaseVersion("0.20.4-8-g0d17a491"))
	assert.Equal(t, "1.2.3", releaseVersion("1.2.3+abc"))
	assert.Equal(t, "1.2.3", releaseVersion("1.2.3"))
	assert.Equal(t, "", releaseVersion(""))
}

func TestModuleDir(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "modules/child", moduleDir("/p", "/p/modules/child"))
	assert.Equal(t, "modules/outer/inner", moduleDir("/p", "/p/modules/outer/inner"))
	assert.Equal(t, "../shared", moduleDir("/p", "/shared"))
	assert.Equal(t, "../home/u/.pulumi/modules/abc", moduleDir("/p", "/home/u/.pulumi/modules/abc"))
	assert.Equal(t, "git::ssh://git@github.com/org/repo.git?ref=v1",
		normalizeModuleSource("git::git@github.com:org/repo.git?ref=v1"))
	assert.Equal(t, "registry.terraform.io/terraform-aws-modules/iam/aws//modules/iam-role",
		normalizeModuleSource("terraform-aws-modules/iam/aws//modules/iam-role"))
	assert.Equal(t, "./modules/child", normalizeModuleSource("./modules/child"))
}

func TestSchemaProviderDir(t *testing.T) {
	t.Parallel()
	dir, ok := SchemaProviderDir("/p/.terraform/providers/registry.terraform.io/pulumi/aws/7.1.0/linux_amd64/terraform-provider-aws")
	assert.True(t, ok)
	assert.Equal(t, "/p/.terraform/providers/registry.terraform.io/pulumi/aws/7.1.0/linux_amd64", dir)
	_, ok = SchemaProviderDir("/usr/local/bin/pulumi-language-hcl")
	assert.False(t, ok)
}

func TestLinkExecutable(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	exe := filepath.Join(dir, "host")
	require.NoError(t, os.WriteFile(exe, []byte("binary"), 0o755))
	dst := filepath.Join(dir, "terraform-provider-aws")
	require.NoError(t, linkExecutable(exe, dst))
	data, err := os.ReadFile(dst)
	require.NoError(t, err)
	assert.Equal(t, "binary", string(data))
}
