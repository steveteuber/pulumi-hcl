terraform {
  required_providers {
    aws = {
      source  = "pulumi/aws"
      version = "7.38.0"
    }
    kubernetes = {
      source  = "pulumi/kubernetes"
      version = "4.34.3"
    }
    guardedmodule = {
      source = "pulumi/guardedmodule"
    }
    tfaws = {
      source  = "hashicorp/aws"
      version = "~> 6.0"
    }
  }
}

data "aws_iam_policy_document" "doc" {
  statement {
    actions   = ["s3:GetObject"]
    resources = ["*"]
  }
}

resource "aws_ec2_instance" "web" {
  instance_type = "t3.micro"

  pulumi {
    protect = true
  }
}

resource "kubernetes_core_v1_namespace" "ns" {
  metadata = {
    name = "demo"
  }
}

resource "guardedmodule_module" "guarded" {
  name = "world"
}

module "outer" {
  source = "./modules/outer"
}

module "bucket" {
  source  = "terraform-aws-modules/s3-bucket/aws"
  version = "4.1.2"
}

resource "pulumi_stack_reference" "network" {
  name = "myorg/networking/prod"
}
