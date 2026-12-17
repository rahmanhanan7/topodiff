data "aws_ami" "ubuntu" {
  most_recent = true
  owners      = ["099720109477"]
}

module "cache" {
  source  = "terraform-aws-modules/elasticache/aws"
  version = "~> 1.4"
  vpc_id  = aws_vpc.main.id
}

resource "aws_vpc" "main" {
  cidr_block = "10.0.0.0/16"
}

resource "aws_subnet" "app" {
  vpc_id     = aws_vpc.main.id
  cidr_block = "10.0.1.0/24"
}

resource "aws_security_group" "api_sg" {
  name   = "api-sg"
  vpc_id = aws_vpc.main.id

  ingress {
    from_port   = 8080
    to_port     = 8080
    protocol    = "tcp"
    cidr_blocks = ["10.0.0.0/16"]
  }
}

resource "aws_lb" "public" {
  name            = "api-alb"
  internal        = false
  subnets         = [aws_subnet.app.id]
  security_groups = [aws_security_group.api_sg.id]
}

resource "aws_instance" "api" {
  ami                    = data.aws_ami.ubuntu.id
  instance_type          = "t3.small"
  subnet_id              = aws_subnet.app.id
  vpc_security_group_ids = [aws_security_group.api_sg.id]
  depends_on             = [module.cache]
}

resource "aws_db_instance" "postgres" {
  engine         = "postgres"
  engine_version = "16.2"
  instance_class = "db.t3.small"
  password       = "rotated-secret-db-password"
  vpc_security_group_ids = [aws_security_group.api_sg.id]
}

resource "aws_s3_bucket" "assets" {
  bucket = "acme-app-assets"
}
