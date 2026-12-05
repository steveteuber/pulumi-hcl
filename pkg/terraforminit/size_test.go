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
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6/tf6server"
	"github.com/pulumi/pulumi/pkg/v3/codegen/schema"
	"github.com/pulumi/pulumi/sdk/v3/go/common/workspace"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

// terraformMaxMessage is the gRPC message limit of Terraform when it reads a
// provider's schema.
const terraformMaxMessage = 256 << 20

// TestKubernetesSchemaSize guards the nesting depth limit: without it the
// GetProviderSchema response of pulumi/kubernetes is about 1 GB and Terraform
// refuses it. It uses a kubernetes schema from the Pulumi schema cache.
func TestKubernetesSchemaSize(t *testing.T) {
	t.Parallel()
	dir, err := workspace.GetPulumiPath("schemas")
	require.NoError(t, err)
	files, err := filepath.Glob(filepath.Join(dir, "kubernetes-*.json"))
	require.NoError(t, err)
	if len(files) == 0 {
		t.Skipf("no kubernetes schema in %s; run `pulumi package get-schema kubernetes` to populate it", dir)
	}
	data, err := os.ReadFile(slices.Max(files))
	require.NoError(t, err)

	var spec schema.PackageSpec
	require.NoError(t, json.Unmarshal(data, &spec))
	pkg, err := schema.ImportSpec(spec, nil, noLoader{}, schema.ValidationOptions{AllowDanglingReferences: true})
	require.NoError(t, err)
	resp, err := ConvertPackage(pkg, nil)
	require.NoError(t, err)

	encoded, err := tf6server.New("kubernetes", &schemaProvider{schema: resp}).GetProviderSchema(t.Context(), nil)
	require.NoError(t, err)
	size := proto.Size(encoded)
	t.Logf("GetProviderSchema response: %d MB", size>>20)
	require.Less(t, size, terraformMaxMessage/2, "the response must stay well below Terraform's gRPC message limit")
}
