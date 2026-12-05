# Providers

Pulumi HCL discovers providers the same way as `opentofu`. If
`terraform.required_providers` is set, then that overrides the default provider
information.

Non-Pulumi providers are bridged into Pulumi's provider ecosystem using
[`pulumi-terraform-provider`](https://www.pulumi.com/registry/packages/terraform-provider/). After changing the set of providers used, you
must run `pulumi install`.

## Usage

### Default

By default, providers are resolved against the [OpenTofu registry](https://opentofu.org/registry/).

```hcl
# Resolves to "registry.opentofu.org/hashicorp/aws".
resource aws_s3_bucket "example" {}
```

This is equivalent to using `pulumi package add aws` in a Pulumi program from
another language.

### Specifying source & version

You can use `terraform.required_providers` to specify a full source & version
pair for a Terraform provider, exactly like `opentofu`:

```hcl
terraform {
  required_providers {
    <name> = {
      source  = "<source>"
      version = "<version constraint>"
    }
  }
}
```

```hcl
terraform {
  required_providers {
    mycloud = {
      source  = "mycorp/mycloud"
      version = "~> 1.0"
    }
  }
}
```

This is equivalent to using `pulumi package add mycorp/mycloud "~> 1.0"` in a
Pulumi program from another language.

### Specifying version

Pulumi HCL also supports the version only syntax in
`terraform.required_providers`:

```hcl
terraform {
  required_providers {
    mycloud = "~> 1.0"
  }
}
```

This is equivalent to the source & version syntax, with the `source` assumed to
be equivalent to the `name`.

### Pulumi Providers

You can consume pulumi providers directly by specifying a `source` prefixed with
`pulumi/`:

```hcl
terraform {
  required_providers {
    mycloud = {
      source  = "pulumi/pulumiservice"
      version = "1.1.0"
    }
  }
}
```

Pulumi providers require a semver version, instead of a full version constraint.

### Pinning the bridge plugin

Non-Pulumi providers are served by a pinned release of the
`terraform-provider` plugin. To use a different release, set the
`terraformProviderVersion` runtime option in `Pulumi.yaml`:

```yaml
runtime:
  name: hcl
  options:
    terraformProviderVersion: 1.3.0
```

### Editor support with Terraform tooling

The Terraform Language Server (terraform-ls, used by the HashiCorp Terraform
extension for VS Code) only knows provider schemas from
`terraform providers schema -json`, which needs an
initialized working directory. `terraform init` cannot install `pulumi/*`
providers and would download the Terraform providers a second time. Set the
`terraformInit` runtime option so that `pulumi install` writes the working
directory from what it already downloaded, without network access:

```yaml
runtime:
  name: hcl
  options:
    terraformInit: true
```

`pulumi install` then writes, into the program directory (`main` of
`Pulumi.yaml`, if set):

- `.terraform/modules/modules.json`, pointing at the local modules and the
  Pulumi module cache;
- `.terraform/providers/`, with a symlink to the package Pulumi downloaded for
  each Terraform provider, and a schema-only provider for each `pulumi/*`
  provider. The latter is a symlink to `pulumi-language-hcl` (a copy if
  symlinks are not possible), which acts as a provider when started under the
  name `terraform-provider-<type>`. When Terraform (or terraform-ls) starts it, it loads
  the Pulumi package schema from Pulumi's caches and serves it as a Terraform
  schema, with Pulumi HCL's naming, the nested `pulumi` block, and, for bridged
  providers such as `pulumi/aws`, the Terraform layout (`statement { ... }`
  blocks) of the resources that Pulumi HCL reads that way. Nothing is
  downloaded at that point;
- `.terraform.lock.hcl`, with the version of each provider and no hashes.

See [examples/autocompletion](../examples/autocompletion) for a working program.

Things to know:

- Git-ignore `.terraform/` and `.terraform.lock.hcl`.
- Terraform tooling offers the resource types of a provider only if the program
  requires it. To complete the resource types of the builtin `pulumi` package,
  such as `pulumi_stack_reference`, add
  `pulumi = { source = "pulumi/pulumi" }` to `required_providers`; Pulumi HCL
  ignores the entry. The same applies to every other provider.
- Do not run `terraform init` afterwards: it cannot install `pulumi/*`
  providers and would replace the lock file.
- Restart the language server after `pulumi install`.
- `pulumi install` downloads the Terraform providers (such as `hashicorp/aws`)
  of the program itself before it writes the working directory, so one run is
  enough.
- The links point to the `pulumi-language-hcl` that ran `pulumi install`; run
  `pulumi install` again after the plugin moves or updates.
- The `terraform` CLI must be installed; terraform-ls runs it.
- On Windows, creating symlinks needs developer mode or administrator rights; without them the executable is copied instead. This is untested.

Known limitations:

- `pulumi.stack` and other `pulumi.*` references are unknown to Terraform
  tooling (`terraform.workspace` already equals the stack name).
- The nested `pulumi` block of `module` calls is not offered and is reported as
  unsupported (`terraform validate` fails on it), because Terraform fixes the
  schema of `module` blocks.
- `aliases` in the `pulumi` block completes the object form of its entries
  (`{ name = "old-name" }`). Terraform cannot type "URN string or object", so
  `terraform validate` rejects a URN string entry.
- terraform-ls still offers write-only attributes, which cannot be referenced
  in Pulumi, as references.

## Configuration

Configure a provider instance with a `provider` block, exactly like
`opentofu`. Use `alias` to declare additional configurations of the same
provider and select one on a resource with the `provider` meta-argument:

```hcl
provider "aws" {
  region = "us-west-2"
}

provider "aws" {
  alias  = "east"
  region = "us-east-1"
}

resource "aws_instance" "web" {
  provider = aws.east
}
```

### Pulumi provider options

Pulumi-specific provider options live in a nested `pulumi` block so they cannot
collide with a provider's own configuration attributes:

```hcl
provider "aws" {
  region = "us-west-2"

  pulumi {
    version             = "6.0.0"
    plugin_download_url = "https://example.com/plugins"
    env_var_mappings    = { AWS_REGION = "region" }
  }
}
```

| Option                      | Description                                          |
|-----------------------------|------------------------------------------------------|
| `version`                   | Provider plugin version                              |
| `plugin_download_url`       | URL to download the provider plugin from             |
| `env_var_mappings`          | Environment variable remappings for the provider     |
| `additional_secret_outputs` | Provider output properties to encrypt in state       |
