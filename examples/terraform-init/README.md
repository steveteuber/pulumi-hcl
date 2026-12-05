# Terraform tooling support

The `terraformInit` runtime option in [Pulumi.yaml](Pulumi.yaml) makes
`pulumi install` write a Terraform working directory (`.terraform/` and
`.terraform.lock.hcl`), so that the Terraform Language Server (terraform-ls)
offers completion, hover and validation for this program, including its
`pulumi/*` providers and the nested `pulumi` block.

## Try it

Requirements: `pulumi`, `pulumi-language-hcl` and `terraform` on your `PATH`.

```sh
pulumi install   # downloads the providers, then writes .terraform/
terraform providers schema -json | jq '.provider_schemas | keys'
terraform validate
```

Open this directory in VS Code with the HashiCorp Terraform extension (or any
terraform-ls client) and restart the language server after `pulumi install`.
Try completing attributes of `aws_ec2_instance`, the `statement` block of
`aws_iam_policy_document` and the `pulumi { ... }` block.

Notes:

- `.terraform/` and `.terraform.lock.hcl` are git-ignored. Do not run
  `terraform init` here, it cannot install `pulumi/*` providers.
- See [docs/providers.md](../../docs/providers.md) for details.
