terraform {
  required_providers {
    # A Pulumi provider: completion comes from its Pulumi schema.
    aws = {
      source  = "pulumi/aws"
      version = "7.38.0"
    }
    # The builtin package, so that pulumi_* resources complete.
    pulumi = {
      source = "pulumi/pulumi"
    }
    # A Terraform provider, downloaded by `pulumi install`.
    random = {
      source  = "hashicorp/random"
      version = "~> 3.6"
    }
  }
}

resource "random_pet" "name" {
  length = 2
}

# Pulumi layout: attributes as in the Pulumi schema.
resource "aws_ec2_instance" "web" {
  instance_type = "t3.micro"

  pulumi {
    protect = true
  }
}

# Terraform layout: bridged data sources keep their blocks.
data "aws_iam_policy_document" "read" {
  statement {
    actions   = ["s3:GetObject"]
    resources = ["*"]
  }
}

module "bucket" {
  source = "./modules/bucket"
  prefix = random_pet.name.id
}
