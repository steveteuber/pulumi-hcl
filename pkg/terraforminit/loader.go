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

	"github.com/blang/semver"
	"github.com/pulumi/pulumi-hcl/pkg/hcl/bridge"
	"github.com/pulumi/pulumi-terraform-bridge/v3/pkg/tfbridge"
	"github.com/pulumi/pulumi/pkg/v3/codegen/convert"
	"github.com/pulumi/pulumi/pkg/v3/codegen/schema"
	pkghost "github.com/pulumi/pulumi/pkg/v3/host"
	"github.com/pulumi/pulumi/pkg/v3/pluginstorage"
	"github.com/pulumi/pulumi/pkg/v3/resource/plugin"
	pkgWorkspace "github.com/pulumi/pulumi/pkg/v3/workspace"
	"github.com/pulumi/pulumi/sdk/v3/go/common/util/contract"
	"github.com/pulumi/pulumi/sdk/v3/go/common/workspace"
	pulumirpc "github.com/pulumi/pulumi/sdk/v3/proto/go"
)

// schemaLoader loads package schemas and Terraform mappings like the Pulumi
// CLI does: from the caches in $PULUMI_HOME/schemas and $PULUMI_HOME/mappings,
// booting the provider plugin only on a cache miss.
type schemaLoader struct {
	host   plugin.Host
	pctx   *plugin.Context
	loader schema.ReferenceLoader
}

// newResolverServer serves a resolver that resolves nothing. Plugins need one
// to complete their handshake, but loading a schema never asks them to
// install further packages.
func newResolverServer(*plugin.Context) pulumirpc.PackageResolverServer {
	return pulumirpc.UnimplementedPackageResolverServer{}
}

func newSchemaLoader(ctx context.Context, dir string) (*schemaLoader, error) {
	host, err := pkghost.New(context.WithoutCancel(ctx), nil, nil, nil,
		pkgWorkspace.EnsureLanguageInstalled, schema.NewLoaderServerFromContext, convert.NewMapperServerFromContext, newResolverServer)
	if err != nil {
		return nil, err
	}
	pctx, err := plugin.NewContext(ctx, nil, nil, host, nil, dir, nil, false, nil, nil)
	if err != nil {
		contract.IgnoreClose(host)
		return nil, err
	}
	return &schemaLoader{host: host, pctx: pctx, loader: schema.NewPluginLoader(pctx)}, nil
}

func (l *schemaLoader) Close() {
	contract.IgnoreClose(l.pctx)
	contract.IgnoreClose(l.host)
}

// Load returns the bound package.
func (l *schemaLoader) Load(ctx context.Context, desc workspace.PackageDescriptor) (*schema.Package, error) {
	sd := &schema.PackageDescriptor{
		Name:        desc.Name,
		Version:     desc.Version,
		DownloadURL: desc.PluginDownloadURL,
	}
	if p := desc.Parameterization; p != nil {
		sd.Parameterization = &schema.ParameterizationDescriptor{Name: p.Name, Version: p.Version, Value: p.Value}
	}
	ref, err := l.loader.LoadPackageReferenceV2(ctx, sd)
	if err != nil {
		return nil, err
	}
	return ref.Definition()
}

// Mapping returns the Terraform bridge mapping of a bridged provider, using
// the mapping cache in $PULUMI_HOME/mappings like the Pulumi CLI. tfProvider is
// the Terraform provider name, e.g. "aws".
func (l *schemaLoader) Mapping(
	ctx context.Context, tfProvider string, desc workspace.PackageDescriptor,
) (*tfbridge.ProviderInfo, error) {
	mapper, err := convert.NewBasePluginMapper(pluginstorage.Instance, "terraform",
		convert.ProviderFactoryFromHost(ctx, l.pctx), func(string) *semver.Version { return nil }, nil)
	if err != nil {
		return nil, err
	}
	return bridge.NewMapperSource(mapper).GetProviderInfo(ctx, tfProvider, &desc)
}
