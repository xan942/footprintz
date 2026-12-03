# Security group and IAM role for the origin server. Inbound: HTTPS from CloudFront only.
# No SSH rule; the SSM agent connects outbound, so Session Manager needs no inbound port.

# AWS-managed prefix list of CloudFront's origin-facing addresses. It counts as ~55 rules
# against the security group's 60-rule quota, so it is the only inbound rule.
data "aws_ec2_managed_prefix_list" "cloudfront" {        # look up the prefix list
  name = "com.amazonaws.global.cloudfront.origin-facing" # by name
}                                                        # end of the lookup

resource "aws_security_group" "origin" {                   # the security group
  name        = "footprintz-origin"                        # group name
  description = "HTTPS from CloudFront only; all outbound" # console description
  vpc_id      = aws_vpc.origin.id                          # in the VPC from network.tf
  tags = {                                                 # console labels
    Name = "footprintz-origin"                             # display name
  }                                                        # end of labels
}                                                          # end of the group

resource "aws_vpc_security_group_ingress_rule" "https_from_cloudfront" { # the only inbound rule
  security_group_id = aws_security_group.origin.id                       # on the group above
  description       = "HTTPS from CloudFront origin-facing servers"      # console description
  ip_protocol       = "tcp"                                              # TCP
  from_port         = 443                                                # port range start
  to_port           = 443                                                # port range end
  prefix_list_id    = data.aws_ec2_managed_prefix_list.cloudfront.id     # source: CloudFront's prefix list
}                                                                        # end of the rule

resource "aws_vpc_security_group_egress_rule" "all_ipv4" { # outbound IPv4
  security_group_id = aws_security_group.origin.id         # on the group above
  description       = "All outbound IPv4"                  # console description
  ip_protocol       = "-1"                                 # all protocols and ports
  cidr_ipv4         = "0.0.0.0/0"                          # any IPv4 destination
}                                                          # end of the rule

resource "aws_vpc_security_group_egress_rule" "all_ipv6" { # outbound IPv6
  security_group_id = aws_security_group.origin.id         # on the group above
  description       = "All outbound IPv6"                  # console description
  ip_protocol       = "-1"                                 # all protocols and ports
  cidr_ipv6         = "::/0"                               # any IPv6 destination
}                                                          # end of the rule

# ── Instance role (SSM) ───────────────────────────────────────────────────

data "aws_iam_policy_document" "origin_trust" { # trust policy
  statement {                                   # one statement
    actions = ["sts:AssumeRole"]                # allow assuming the role
    principals {                                # by
      type        = "Service"                   # an AWS service
      identifiers = ["ec2.amazonaws.com"]       # EC2
    }                                           # end of principals
  }                                             # end of the statement
}                                               # end of the trust policy

resource "aws_iam_role" "origin" {                                    # the instance role
  name               = "footprintz-origin"                            # role name
  description        = "Origin EC2: SSM Session Manager only"         # console description
  assume_role_policy = data.aws_iam_policy_document.origin_trust.json # trust policy above
}                                                                     # end of the role

resource "aws_iam_role_policy_attachment" "origin_ssm" {              # attach a managed policy
  role       = aws_iam_role.origin.name                               # to the role above
  policy_arn = "arn:aws:iam::aws:policy/AmazonSSMManagedInstanceCore" # SSM agent registration and sessions
}                                                                     # end of the attachment

resource "aws_iam_instance_profile" "origin" { # instance profile (how EC2 receives a role)
  name = "footprintz-origin"                   # profile name
  role = aws_iam_role.origin.name              # the role above
}                                              # end of the profile
