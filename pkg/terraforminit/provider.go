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
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6/tf6server"
	"github.com/pulumi/pulumi-terraform-bridge/v3/pkg/tfbridge"
	"github.com/pulumi/pulumi/pkg/v3/codegen/schema"
	"github.com/pulumi/pulumi/sdk/v3/go/common/workspace"
)

// descriptorFileName holds the descriptor of the Pulumi package a schema-only
// provider serves, in the format of sdks/*/hcl.sdk.json. Without it, the
// provider serves an empty schema.
const descriptorFileName = "hcl.sdk.json"

// providerPrefix starts the name of every Terraform provider executable.
const providerPrefix = "terraform-provider-"

// SchemaProviderDir reports whether the language host was started as a
// schema-only provider, that is through a link named terraform-provider-<type>
// that `pulumi install` wrote, and returns the directory of that link.
func SchemaProviderDir(arg0 string) (string, bool) {
	if !strings.HasPrefix(filepath.Base(arg0), providerPrefix) {
		return "", false
	}
	dir, err := filepath.Abs(filepath.Dir(arg0))
	return dir, err == nil
}

// ServeSchemaProvider serves the schema-only provider in dir over the
// Terraform plugin protocol, until Terraform stops it. The schema is loaded
// from the plugin cache of Pulumi when the provider starts. If that fails, the
// provider serves an empty schema and reports the error on stderr, since
// Terraform would fail for all providers otherwise.
func ServeSchemaProvider(ctx context.Context, dir string) error {
	// Terraform runs the provider in <type>/<version>/<os>_<arch>.
	name := filepath.Base(filepath.Dir(filepath.Dir(dir)))

	resp := emptySchema()
	data, err := os.ReadFile(filepath.Join(dir, descriptorFileName))
	switch {
	case err == nil:
		var desc workspace.PackageDescriptor
		if err := json.Unmarshal(data, &desc); err != nil {
			return fmt.Errorf("parsing %s: %w", descriptorFileName, err)
		}
		loaded, err := loadProviderSchema(ctx, dir, desc)
		if err != nil {
			fmt.Fprintf(os.Stderr, "warning: serving an empty schema for %s: %v\n", name, err)
		} else {
			resp = loaded
		}
	case !os.IsNotExist(err):
		return err
	}
	return tf6server.Serve("registry.terraform.io/pulumi/"+name, func() tfprotov6.ProviderServer {
		return &schemaProvider{schema: resp}
	})
}

func emptySchema() *tfprotov6.GetProviderSchemaResponse {
	return &tfprotov6.GetProviderSchemaResponse{
		Provider:          &tfprotov6.Schema{Block: &tfprotov6.SchemaBlock{}},
		ResourceSchemas:   map[string]*tfprotov6.Schema{},
		DataSourceSchemas: map[string]*tfprotov6.Schema{},
	}
}

// loadProviderSchema converts the schema of a Pulumi package, and for bridged
// providers its Terraform mapping, like the Pulumi CLI loads them: from the
// caches in $PULUMI_HOME, booting the plugin only on a cache miss.
func loadProviderSchema(
	ctx context.Context, dir string, desc workspace.PackageDescriptor,
) (*tfprotov6.GetProviderSchemaResponse, error) {
	schemas, err := newSchemaLoader(ctx, dir)
	if err != nil {
		return nil, err
	}
	defer schemas.Close()

	pkg, err := schemas.Load(ctx, desc)
	if err != nil {
		return nil, fmt.Errorf("loading schema: %w", err)
	}
	var mapping *tfbridge.ProviderInfo
	if isBridged(pkg, desc) {
		if mapping, err = schemas.Mapping(ctx, pkg.Name, desc); err != nil {
			fmt.Fprintf(os.Stderr, "warning: loading the Terraform mapping of %s: %v\n", pkg.Name, err)
		}
	}
	return ConvertPackage(pkg, mapping)
}

// isBridged reports whether a package is a Terraform provider bridged to
// Pulumi, like pulumi/aws or a parameterized pulumi/terraform-provider. Only
// those have a Terraform mapping, so other plugins need not be started to ask.
func isBridged(pkg *schema.Package, desc workspace.PackageDescriptor) bool {
	return strings.Contains(pkg.Attribution, "Terraform Provider") ||
		(desc.Name == "terraform-provider" && desc.Parameterization != nil)
}

var errUnsupported = errors.New(
	"this provider only serves schemas for editor tooling; use `pulumi` to deploy")

// schemaProvider serves a static schema. Validation succeeds unconditionally,
// every other RPC fails because the provider never manages resources.
type schemaProvider struct {
	tfprotov6.ProviderServer
	schema *tfprotov6.GetProviderSchemaResponse
}

func (p *schemaProvider) GetMetadata(
	context.Context, *tfprotov6.GetMetadataRequest,
) (*tfprotov6.GetMetadataResponse, error) {
	resp := &tfprotov6.GetMetadataResponse{ServerCapabilities: p.schema.ServerCapabilities}
	for _, name := range slices.Sorted(maps.Keys(p.schema.ResourceSchemas)) {
		resp.Resources = append(resp.Resources, tfprotov6.ResourceMetadata{TypeName: name})
	}
	for _, name := range slices.Sorted(maps.Keys(p.schema.DataSourceSchemas)) {
		resp.DataSources = append(resp.DataSources, tfprotov6.DataSourceMetadata{TypeName: name})
	}
	return resp, nil
}

func (p *schemaProvider) GetProviderSchema(
	context.Context, *tfprotov6.GetProviderSchemaRequest,
) (*tfprotov6.GetProviderSchemaResponse, error) {
	return p.schema, nil
}

func (p *schemaProvider) GetResourceIdentitySchemas(
	context.Context, *tfprotov6.GetResourceIdentitySchemasRequest,
) (*tfprotov6.GetResourceIdentitySchemasResponse, error) {
	return &tfprotov6.GetResourceIdentitySchemasResponse{}, nil
}

func (p *schemaProvider) GetFunctions(
	context.Context, *tfprotov6.GetFunctionsRequest,
) (*tfprotov6.GetFunctionsResponse, error) {
	return &tfprotov6.GetFunctionsResponse{}, nil
}

func (p *schemaProvider) ValidateProviderConfig(
	_ context.Context, req *tfprotov6.ValidateProviderConfigRequest,
) (*tfprotov6.ValidateProviderConfigResponse, error) {
	return &tfprotov6.ValidateProviderConfigResponse{PreparedConfig: req.Config}, nil
}

func (p *schemaProvider) ValidateResourceConfig(
	context.Context, *tfprotov6.ValidateResourceConfigRequest,
) (*tfprotov6.ValidateResourceConfigResponse, error) {
	return &tfprotov6.ValidateResourceConfigResponse{}, nil
}

func (p *schemaProvider) ValidateDataResourceConfig(
	context.Context, *tfprotov6.ValidateDataResourceConfigRequest,
) (*tfprotov6.ValidateDataResourceConfigResponse, error) {
	return &tfprotov6.ValidateDataResourceConfigResponse{}, nil
}

func (p *schemaProvider) StopProvider(
	context.Context, *tfprotov6.StopProviderRequest,
) (*tfprotov6.StopProviderResponse, error) {
	return &tfprotov6.StopProviderResponse{}, nil
}

func (p *schemaProvider) ConfigureProvider(context.Context, *tfprotov6.ConfigureProviderRequest) (*tfprotov6.ConfigureProviderResponse, error) {
	return nil, errUnsupported
}

func (p *schemaProvider) UpgradeResourceState(context.Context, *tfprotov6.UpgradeResourceStateRequest) (*tfprotov6.UpgradeResourceStateResponse, error) {
	return nil, errUnsupported
}

func (p *schemaProvider) ReadResource(context.Context, *tfprotov6.ReadResourceRequest) (*tfprotov6.ReadResourceResponse, error) {
	return nil, errUnsupported
}

func (p *schemaProvider) PlanResourceChange(context.Context, *tfprotov6.PlanResourceChangeRequest) (*tfprotov6.PlanResourceChangeResponse, error) {
	return nil, errUnsupported
}

func (p *schemaProvider) ApplyResourceChange(context.Context, *tfprotov6.ApplyResourceChangeRequest) (*tfprotov6.ApplyResourceChangeResponse, error) {
	return nil, errUnsupported
}

func (p *schemaProvider) ReadDataSource(context.Context, *tfprotov6.ReadDataSourceRequest) (*tfprotov6.ReadDataSourceResponse, error) {
	return nil, errUnsupported
}
