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

// Package terraforminit prepares a Terraform-compatible working directory for
// an HCL program from what `pulumi install` already downloaded, so that
// `terraform providers schema -json` works without `terraform init` and
// Terraform tooling such as terraform-ls can offer completion for Pulumi HCL
// programs.
package terraforminit

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"

	"github.com/blang/semver"
	"github.com/pulumi/pulumi-hcl/vendored/copy"
	"github.com/pulumi/pulumi/sdk/v3/go/common/workspace"
)

// ProviderRequirement is a Terraform provider that the program requires.
type ProviderRequirement struct {
	// Source is the provider source, e.g. "hashicorp/aws".
	Source string
	// Constraint is the merged version constraint, or "".
	Constraint string
}

// Options configures Install.
type Options struct {
	// ProgramDir is the directory of the HCL program, which respects `main` of
	// Pulumi.yaml. The Terraform files are written there.
	ProgramDir string
	// Modules are the module calls of the program, at any depth.
	Modules []ModuleRecord
	// TerraformProviders are the non-Pulumi providers the program requires.
	TerraformProviders []ProviderRequirement
	// PulumiPackages are the descriptors of the pulumi/* providers the program
	// requires, keyed by package name.
	PulumiPackages map[string]workspace.PackageDescriptor
	// BuiltinSource is the source of the provider of the builtin `pulumi`
	// package (pulumi_stack_reference), or "" if the program does not use it.
	BuiltinSource string
	// BuiltinVersion is the version to lock for it, the version of the language host.
	BuiltinVersion string
	// Stdout and Stderr receive progress and warnings.
	Stdout, Stderr io.Writer
}

// Install writes .terraform/modules/modules.json, .terraform/providers and
// .terraform.lock.hcl to the program directory, like
// `terraform init -backend=false` would, without network access.
func Install(opts Options) error {
	out := func(format string, args ...any) { _, _ = fmt.Fprintf(opts.Stdout, format+"\n", args...) }
	warn := func(format string, args ...any) { _, _ = fmt.Fprintf(opts.Stderr, "warning: "+format+"\n", args...) }
	programDir := opts.ProgramDir
	executable, err := os.Executable()
	if err != nil {
		return err
	}

	// Start from scratch so that nothing of an earlier `terraform init`
	// remains that does not match the lock file.
	for _, sub := range []string{"providers", "modules"} {
		if err := os.RemoveAll(filepath.Join(programDir, terraformDir, sub)); err != nil {
			return err
		}
	}

	var installed []installedProvider
	for _, req := range opts.TerraformProviders {
		addr, err := parseProviderAddr(req.Source)
		if err != nil {
			warn("skipping provider %q: %v", req.Source, err)
			continue
		}
		p, err := installTerraformProvider(programDir, executable, addr, req.Constraint, warn)
		if err != nil {
			return fmt.Errorf("provider %s: %w", addr, err)
		}
		installed = append(installed, p)
	}
	for _, name := range slices.Sorted(maps.Keys(opts.PulumiPackages)) {
		desc := opts.PulumiPackages[name]
		addr := providerAddr{Host: terraformRegistryHost, Namespace: "pulumi", Type: name}
		v := lockedVersion(versionString(desc))
		// The schema is not loaded here: the provider does that when Terraform
		// starts it, when all plugins are installed.
		if err := writeSchemaPackage(providerPackageDir(programDir, addr, v), executable, name, &desc); err != nil {
			return fmt.Errorf("provider %s: %w", addr, err)
		}
		installed = append(installed, installedProvider{addr: addr, version: v})
	}

	if opts.BuiltinSource != "" {
		addr, err := parseProviderAddr(opts.BuiltinSource)
		if err != nil {
			return fmt.Errorf("provider %q: %w", opts.BuiltinSource, err)
		}
		desc := workspace.PackageDescriptor{PluginDescriptor: workspace.PluginDescriptor{Name: "pulumi"}}
		v := lockedVersion(releaseVersion(opts.BuiltinVersion))
		if err := writeSchemaPackage(providerPackageDir(programDir, addr, v), executable, addr.Type, &desc); err != nil {
			return fmt.Errorf("provider %s: %w", addr, err)
		}
		installed = append(installed, installedProvider{addr: addr, version: v})
	}

	records := append([]ModuleRecord{{Dir: "."}}, opts.Modules...)
	if err := writeModulesManifest(programDir, records); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(programDir, lockFileName), []byte(lockFileContent(installed)), 0o644); err != nil {
		return err
	}
	out("Wrote %s and %s for %d modules and %d providers.",
		filepath.Join(terraformDir, "modules", "modules.json"), lockFileName, len(opts.Modules), len(installed))
	return nil
}

func versionString(desc workspace.PackageDescriptor) string {
	if v := desc.PackageVersion(); v != nil {
		return v.String()
	}
	return ""
}

// installTerraformProvider symlinks the package Pulumi downloaded for a
// Terraform provider. If it is not found, an empty schema-only provider takes
// its place, since `terraform providers schema` would fail for all providers
// otherwise.
func installTerraformProvider(
	programDir, executable string, addr providerAddr, constraint string, warn func(string, ...any),
) (installedProvider, error) {
	target, v, err := resolveTerraformProvider(addr, constraint)
	if err != nil {
		warn("%v (run `pulumi install` first); using an empty schema for %s", err, addr)
		v = lockedVersion(exactVersion(constraint))
		return installedProvider{addr: addr, version: v},
			writeSchemaPackage(providerPackageDir(programDir, addr, v), executable, addr.Type, nil)
	}
	dir := providerPackageDir(programDir, addr, v)
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		return installedProvider{}, err
	}
	return installedProvider{addr: addr, version: v}, os.Symlink(target, dir)
}

// releaseVersion drops the pre-release and build parts of v. Terraform does not
// select a pre-release version for a requirement without a version constraint,
// which the builtin provider has.
func releaseVersion(v string) string {
	parsed, err := semver.ParseTolerant(v)
	if err != nil {
		return v
	}
	parsed.Pre, parsed.Build = nil, nil
	return parsed.String()
}

// lockedVersion returns v for the lock file. Terraform rejects 0.0.0, which
// components often report, so that and unknown versions become 0.0.1.
func lockedVersion(v string) string {
	if parsed, err := semver.ParseTolerant(v); err == nil && (parsed.Major|parsed.Minor|parsed.Patch) != 0 {
		return v
	}
	return fallbackVersion
}

// writeSchemaPackage writes a schema-only provider: a link to the language host
// and, unless the provider serves an empty schema, the descriptor of the Pulumi
// package it serves, in the format of sdks/*/hcl.sdk.json.
func writeSchemaPackage(dir, executable, providerType string, desc *workspace.PackageDescriptor) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if desc != nil {
		data, err := json.MarshalIndent(desc, "", "  ")
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dir, descriptorFileName), append(data, '\n'), 0o644); err != nil {
			return err
		}
	}
	return linkExecutable(executable, filepath.Join(dir, providerExecutableName(providerType)))
}

// providerExecutableName is the name Terraform looks for in a provider
// package: terraform-provider-<type>, optionally followed by _ or . and more,
// but no version is needed.
func providerExecutableName(providerType string) string {
	name := providerPrefix + providerType
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	return name
}

// linkExecutable makes dst run the language host. Like `terraform init`, it
// symlinks and copies the file if that fails, for example on Windows without
// the privilege to create symlinks.
func linkExecutable(executable, dst string) error {
	if err := os.Symlink(executable, dst); err == nil {
		return nil
	}
	if err := copy.CopyFile(executable, dst); err != nil {
		return fmt.Errorf("failed to either symlink or copy %s to %s: %w", executable, dst, err)
	}
	return os.Chmod(dst, 0o755)
}
