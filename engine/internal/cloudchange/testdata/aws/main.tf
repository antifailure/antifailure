terraform {
  required_version = ">= 1.6"
  required_providers {
    aws = {
      source  = "hashicorp/aws"
      version = "~> 5.60"
    }
  }
}

variable "db_password" {
  type      = string
  sensitive = true
}

variable "web_memory" {
  type    = number
  default = 1024
}

locals {
  name = "shop"
}

resource "aws_db_instance" "main" {
  identifier              = "${local.name}-db"
  engine                  = "postgres"
  engine_version          = "16.3"
  instance_class          = "db.r6g.large"
  allocated_storage       = 100
  username                = "shop"
  password                = var.db_password
  storage_encrypted       = true
  publicly_accessible     = false
  deletion_protection     = true
  backup_retention_period = 7
  multi_az                = true

  tags = {
    app = local.name
  }

  lifecycle {
    prevent_destroy = true
  }
}

resource "aws_s3_bucket" "uploads" {
  bucket = "shop-uploads-prod"
}

resource "aws_s3_bucket_versioning" "uploads" {
  bucket = aws_s3_bucket.uploads.id
  versioning_configuration {
    status = "Enabled"
  }
}

resource "aws_s3_bucket_policy" "uploads" {
  bucket = aws_s3_bucket.uploads.id
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect    = "Allow"
      Principal = { AWS = "arn:aws:iam::123456789012:role/shop" }
      Action    = "s3:GetObject"
      Resource  = "arn:aws:s3:::shop-uploads-prod/*"
    }]
  })
}

resource "aws_dynamodb_table" "sessions" {
  count        = 1
  name         = "sessions"
  billing_mode = "PAY_PER_REQUEST"
  hash_key     = "id"
  attribute {
    name = "id"
    type = "S"
  }
}

resource "aws_security_group" "db" {
  name = "db"
  ingress {
    from_port   = 5432
    to_port     = 5432
    protocol    = "tcp"
    cidr_blocks = ["10.0.0.0/16"]
  }
}

resource "aws_security_group" "lb" {
  name = "lb"
  ingress {
    from_port   = 443
    to_port     = 443
    protocol    = "tcp"
    cidr_blocks = ["0.0.0.0/0"]
  }
}

resource "aws_lb_target_group" "web" {
  name     = "web"
  port     = 3000
  protocol = "HTTP"
  health_check {
    path = "/healthz"
  }
}

resource "aws_ecs_service" "web" {
  name          = "web"
  desired_count = 3
}

resource "aws_ecs_task_definition" "web" {
  family = "web"
  cpu    = 512
  memory = var.web_memory
  container_definitions = jsonencode([{
    name         = "web"
    image        = "example/web:1.2.0"
    portMappings = [{ containerPort = 3000 }]
    environment = [
      { name = "NODE_ENV", value = "production" },
      { name = "DATABASE_HOST", value = aws_db_instance.main.address },
      { name = "OLD_FLAG", value = "1" },
    ]
    secrets = [{ name = "STRIPE_KEY", valueFrom = "arn:aws:ssm:eu-west-1:123456789012:parameter/stripe" }]
  }])
}
