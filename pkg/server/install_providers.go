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

package server

import (
	"context"
	"fmt"
	"io"
	"path/filepath"

	"github.com/pulumi/pulumi/pkg/v3/backend/diy/unauthenticatedregistry"
	"github.com/pulumi/pulumi/pkg/v3/cmd/pulumi/packageinstallation"
	"github.com/pulumi/pulumi/pkg/v3/cmd/pulumi/packageresolution"
	"github.com/pulumi/pulumi/pkg/v3/cmd/pulumi/packageworkspace"
	"github.com/pulumi/pulumi/pkg/v3/codegen/convert"
	"github.com/pulumi/pulumi/pkg/v3/codegen/schema"
	pkghost "github.com/pulumi/pulumi/pkg/v3/host"
	"github.com/pulumi/pulumi/pkg/v3/pluginstorage"
	"github.com/pulumi/pulumi/pkg/v3/resource/plugin"
	pkgWorkspace "github.com/pulumi/pulumi/pkg/v3/workspace"
	"github.com/pulumi/pulumi/sdk/v3/go/common/diag"
	"github.com/pulumi/pulumi/sdk/v3/go/common/diag/colors"
	"github.com/pulumi/pulumi/sdk/v3/go/common/env"
	"github.com/pulumi/pulumi/sdk/v3/go/common/util/contract"
	"github.com/pulumi/pulumi/sdk/v3/go/common/workspace"
	pulumirpc "github.com/pulumi/pulumi/sdk/v3/proto/go"
)

// installTerraformProviders downloads the Terraform providers of the program,
// as the CLI does for the specs of GetRequiredPackages after InstallDependencies
// returns. The Terraform working directory needs them while it is written, so
// they are installed here already; the CLI finds them installed afterwards.
func (host *LanguageHost) installTerraformProviders(
	ctx context.Context, info *pulumirpc.ProgramInfo, stdout, stderr io.Writer,
) error {
	required, err := host.GetRequiredPackages(ctx, &pulumirpc.GetRequiredPackagesRequest{Info: info})
	if err != nil {
		return err
	}
	var specs []workspace.PackageSpec
	for _, s := range required.Specs {
		specs = append(specs, workspace.PackageSpec{
			Source: s.Source, Version: s.Version, Parameters: s.Parameters,
			PluginDownloadURL: s.Server, Checksums: s.Checksums,
		})
	}
	if len(specs) == 0 {
		return nil
	}

	proj, err := workspace.LoadProject(filepath.Join(info.RootDirectory, "Pulumi.yaml"))
	if err != nil {
		return fmt.Errorf("loading Pulumi.yaml: %w", err)
	}
	d := diag.DefaultSink(stdout, stderr, diag.FormatOptions{Color: colors.Never})
	reg := unauthenticatedregistry.New(d, env.Global())
	pluginHost, err := pkghost.New(context.WithoutCancel(ctx), d, d, nil, pkgWorkspace.EnsureLanguageInstalled,
		schema.NewLoaderServerFromContext, convert.NewMapperServerFromContext, packageworkspace.NewResolverServer(reg))
	if err != nil {
		return err
	}
	defer contract.IgnoreClose(pluginHost)
	pctx, err := plugin.NewContext(ctx, d, d, pluginHost, nil, info.RootDirectory, nil, false, nil, nil)
	if err != nil {
		return err
	}
	defer contract.IgnoreClose(pctx)

	ws := packageworkspace.New(pluginstorage.Instance, pkgWorkspace.Instance, pctx, stdout, stderr, nil,
		packageworkspace.Options{})
	_, err = packageinstallation.InstallPluginSet(ctx, nil, specs, proj, info.RootDirectory,
		packageinstallation.Options{
			Options: packageresolution.Options{
				ResolveVersionWithLocalWorkspace:           true,
				ResolveWithRegistry:                        !env.DisableRegistryResolve.Value(),
				AllowNonInvertableLocalWorkspaceResolution: true,
			},
		}, reg, ws)
	return err
}
