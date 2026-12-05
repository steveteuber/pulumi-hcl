# Original `terraform init`

This is the plain Terraform counterpart of [terraform-init](../terraform-init):
it uses only Terraform providers, and is initialized by the real
`terraform init`. Run it to compare the working directory Terraform writes with
the one `pulumi install` writes for the `terraformInit` runtime option.

```sh
terraform init
find .terraform -type f -o -type l | sort
cat .terraform/modules/modules.json
cat .terraform.lock.hcl
```

What `terraform init` writes:

- `.terraform/providers/<host>/<namespace>/<type>/<version>/<os>_<arch>/`
  with the downloaded provider package: the executable
  (`terraform-provider-<type>_v<version>_x5`, where `_x5` marks the plugin
  protocol) and the license file.
- `.terraform/modules/modules.json` with one record per module call and the
  root module, `Dir` relative to the working directory.
- `.terraform.lock.hcl` with `version`, `constraints` and `hashes` (`h1:` for
  the unpacked package and `zh:` for the downloaded archives) per provider.

Terraform finds a provider's executable by the prefix
`terraform-provider-<type>`, optionally followed by `_` or `.` and anything
else; the version is not required in the name. The `terraformInit` runtime
option writes a link to the language host with that name, so no version suffix is needed.
