terraform {
  required_providers {
    aws = {
      source = "pulumi/aws"
    }
  }
}

variable "prefix" {
  type = string
}

resource "aws_s3_bucket" "this" {
  bucket = "${var.prefix}-bucket"
}
