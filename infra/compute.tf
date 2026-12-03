# The origin server, its Elastic IP, and daily snapshots via Data Lifecycle Manager.

locals {                             # local values
  origin_instance_type = "t4g.small" # free-trial size until 2026-12-31; change to "t4g.micro" before then (stop/start, not a replace)
}                                    # end of locals

# Canonical's public SSM parameter holding the current Ubuntu 24.04 arm64 gp3 AMI ID.
data "aws_ssm_parameter" "ubuntu_ami" {                                                       # read the parameter
  name = "/aws/service/canonical/ubuntu/server/24.04/stable/current/arm64/hvm/ebs-gp3/ami-id" # parameter path
}                                                                                             # end of the lookup

resource "aws_instance" "origin" {                                          # the EC2 instance
  ami                    = data.aws_ssm_parameter.ubuntu_ami.insecure_value # AMI ID (insecure_value: shown in plans, not marked sensitive)
  instance_type          = local.origin_instance_type                       # size, from locals
  subnet_id              = aws_subnet.origin.id                             # subnet from network.tf
  vpc_security_group_ids = [aws_security_group.origin.id]                   # security group from security.tf
  iam_instance_profile   = aws_iam_instance_profile.origin.name             # SSM instance profile from security.tf
  ipv6_address_count     = 1                                                # one IPv6 address

  credit_specification {     # burstable CPU credits
    cpu_credits = "standard" # throttle when credits run out instead of billing surplus credits
  }                          # end of credits

  metadata_options {                         # instance metadata service
    http_tokens                 = "required" # IMDSv2 only (session token required)
    http_put_response_hop_limit = 1          # token can't be forwarded past the instance
    http_endpoint               = "enabled"  # IMDS on (the SSM agent uses it)
  }                                          # end of metadata options

  root_block_device {                 # root volume
    volume_type = "gp3"               # SSD type
    volume_size = 8                   # size in GB
    encrypted   = true                # encrypted with the AWS-managed EBS key
    tags = {                          # volume labels
      Name = "footprintz-origin-root" # display name
    }                                 # end of labels
  }                                   # end of the root volume

  tags = {                         # instance labels
    Name     = "footprintz-origin" # display name
    Snapshot = "daily"             # matched by the DLM policy's target_tags below
  }                                # end of labels

  lifecycle {              # change handling
    ignore_changes = [ami] # a new AMI in the parameter doesn't replace the instance
  }                        # end of lifecycle
}                          # end of the instance

resource "aws_eip" "origin" {                # Elastic IP
  domain   = "vpc"                           # VPC scope
  instance = aws_instance.origin.id          # attached to the instance above
  tags = {                                   # console labels
    Name = "footprintz-origin"               # display name
  }                                          # end of labels
  depends_on = [aws_internet_gateway.origin] # needs the VPC's internet gateway first
}                                            # end of the Elastic IP

# ── Snapshots ─────────────────────────────────────────────────────────────

data "aws_iam_policy_document" "dlm_trust" { # trust policy
  statement {                                # one statement
    actions = ["sts:AssumeRole"]             # allow assuming the role
    principals {                             # by
      type        = "Service"                # an AWS service
      identifiers = ["dlm.amazonaws.com"]    # Data Lifecycle Manager
    }                                        # end of principals
  }                                          # end of the statement
}                                            # end of the trust policy

resource "aws_iam_role" "dlm" {                                          # role DLM runs as
  name               = "footprintz-dlm"                                  # role name
  description        = "Data Lifecycle Manager: origin server snapshots" # console description
  assume_role_policy = data.aws_iam_policy_document.dlm_trust.json       # trust policy above
}                                                                        # end of the role

resource "aws_iam_role_policy_attachment" "dlm" {                                        # attach a managed policy
  role       = aws_iam_role.dlm.name                                                     # to the role above
  policy_arn = "arn:aws:iam::aws:policy/service-role/AWSDataLifecycleManagerServiceRole" # create and delete EBS snapshots
}                                                                                        # end of the attachment

resource "aws_dlm_lifecycle_policy" "origin" {          # the snapshot policy
  description        = "footprintz origin daily keep 7" # console description (letters, digits, spaces, - and _ only)
  execution_role_arn = aws_iam_role.dlm.arn             # runs as the role above
  state              = "ENABLED"                        # active

  policy_details {                # policy settings
    resource_types = ["INSTANCE"] # multi-volume snapshots of whole instances
    target_tags = {               # instances to snapshot
      Snapshot = "daily"          # tag match
    }                             # end of the target

    schedule {                   # one schedule
      name      = "daily-keep-7" # schedule name
      copy_tags = true           # copy instance tags onto each snapshot

      create_rule {               # when to snapshot
        interval      = 24        # every 24
        interval_unit = "HOURS"   # hours
        times         = ["09:00"] # start time, UTC
      }                           # end of the create rule

      retain_rule { # retention
        count = 7   # keep the newest 7
      }             # end of the retain rule
    }               # end of the schedule
  }                 # end of the policy settings
}                   # end of the policy
