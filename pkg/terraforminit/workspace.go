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
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/hashicorp/go-version"
	"github.com/pulumi/pulumi-hcl/vendored/addrs"
	"github.com/pulumi/pulumi/sdk/v3/go/common/workspace"
)

const (
	terraformDir = ".terraform"
	lockFileName = ".terraform.lock.hcl"

	// terraformRegistryHost is the host Terraform knows the public providers
	// under. Pulumi downloads the same providers from registry.opentofu.org.
	terraformRegistryHost = "registry.terraform.io"

	// fallbackVersion is locked when no version is known. Terraform rejects
	// 0.0.0 as a locked version.
	fallbackVersion = "0.0.1"
)

// ModuleRecord is an entry of .terraform/modules/modules.json.
type ModuleRecord struct {
	Key     string `json:"Key"`
	Source  string `json:"Source"`
	Version string `json:"Version,omitempty"`
	Dir     string `json:"Dir"`
}

// providerAddr is the Terraform address of a provider.
type providerAddr struct {
	Host, Namespace, Type string
}

func (a providerAddr) String() string { return a.Host + "/" + a.Namespace + "/" + a.Type }

func parseProviderAddr(source string) (providerAddr, error) {
	p, diags := addrs.ParseProviderSourceString(source)
	if diags.HasErrors() {
		return providerAddr{}, diags.Err()
	}
	host := p.Hostname.String()
	if p.Hostname == addrs.DefaultProviderRegistryHost {
		host = terraformRegistryHost
	}
	return providerAddr{Host: host, Namespace: p.Namespace, Type: p.Type}, nil
}

// NewModuleRecord returns the record of the module call key, which loaded the
// module at path from source.
func NewModuleRecord(programDir, key, source, version, path string) ModuleRecord {
	return ModuleRecord{Key: key, Source: normalizeModuleSource(source), Version: version, Dir: moduleDir(programDir, path)}
}

// normalizeModuleSource returns source in the form `terraform init` records it,
// for example git::ssh://git@github.com/org/repo.git for the scp-like
// git@github.com:org/repo.git. terraform-ls finds the installed module of a
// call by this form.
func normalizeModuleSource(source string) string {
	addr, err := addrs.ParseModuleSource(source)
	if err != nil {
		return source
	}
	// The default registry of the vendored parser is OpenTofu's.
	return strings.Replace(addr.String(), "registry.opentofu.org/", terraformRegistryHost+"/", 1)
}

// moduleDir returns the Dir of a module record, relative to the working
// directory and with slashes like `terraform init` writes it, because
// terraform-ls joins it to the working directory. It stays absolute if there
// is no relative path, for example across Windows drives.
func moduleDir(programDir, path string) string {
	if rel, err := filepath.Rel(programDir, path); err == nil {
		return filepath.ToSlash(rel)
	}
	return path
}

// exactVersion returns the version pinned by an exact constraint like "1.2.3"
// or "= 1.2.3" in a comma-separated list of constraints, or "" if there is none.
func exactVersion(constraints string) string {
	for c := range strings.SplitSeq(constraints, ",") {
		c = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(c), "="))
		if v, err := version.NewVersion(c); err == nil {
			return v.String()
		}
	}
	return ""
}

func platform() string { return runtime.GOOS + "_" + runtime.GOARCH }

// resolveTerraformProvider finds the newest version of a Terraform provider in
// the cache `pulumi install` downloaded it to that satisfies all constraints.
func resolveTerraformProvider(addr providerAddr, constraint string) (dir, selected string, err error) {
	cacheRoot, err := workspace.GetPulumiPath("dynamic_tf_plugins")
	if err != nil {
		return "", "", err
	}
	constraints, err := version.NewConstraint(constraint)
	if err != nil && constraint != "" {
		return "", "", fmt.Errorf("invalid version constraints %q: %w", constraint, err)
	}

	// Any registry host: Pulumi downloads from registry.opentofu.org, which
	// serves the same namespaces and types as registry.terraform.io.
	pattern := filepath.Join(cacheRoot, "*", addr.Namespace, addr.Type, "*", platform())
	matches, _ := filepath.Glob(pattern)

	var best *version.Version
	for _, m := range matches {
		v, err := version.NewVersion(filepath.Base(filepath.Dir(m)))
		if err != nil || (constraint != "" && !constraints.Check(v)) {
			continue
		}
		if best == nil || v.GreaterThan(best) {
			best, dir = v, m
		}
	}
	if best == nil {
		return "", "", fmt.Errorf("no cached version of %s matching %q in %s", addr, constraint, cacheRoot)
	}
	return dir, best.Original(), nil
}

// providerPackageDir is where Terraform expects an installed provider.
func providerPackageDir(programDir string, addr providerAddr, v string) string {
	return filepath.Join(programDir, terraformDir, "providers", addr.Host, addr.Namespace, addr.Type, v, platform())
}

func writeModulesManifest(programDir string, records []ModuleRecord) error {
	dir := filepath.Join(programDir, terraformDir, "modules")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	data, err := json.Marshal(struct {
		Modules []ModuleRecord `json:"Modules"`
	}{records})
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "modules.json"), data, 0o644)
}

// installedProvider is a provider package placed in .terraform/providers.
type installedProvider struct {
	addr    providerAddr
	version string
}

func lockFileContent(providers []installedProvider) string {
	providers = slices.Clone(providers)
	slices.SortFunc(providers, func(a, b installedProvider) int {
		return strings.Compare(a.addr.String(), b.addr.String())
	})
	var b strings.Builder
	b.WriteString("# This file is maintained automatically by \"pulumi install\".\n")
	b.WriteString("# Manual edits may be lost in future updates.\n")
	for _, p := range providers {
		// "constraints" is omitted: Terraform only accepts its own normalized
		// notation there. "hashes" is omitted: Terraform and terraform-ls only
		// need the version for packages that are already installed.
		fmt.Fprintf(&b, "\nprovider %q {\n  version = %q\n}\n", p.addr.String(), p.version)
	}
	return b.String()
}
