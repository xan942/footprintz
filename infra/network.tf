# Network for the origin server: one VPC, one dual-stack public subnet, an internet gateway
# and a route table. The subnet is public so the server can reach package mirrors and SSM;
# inbound traffic is still limited by the security group in security.tf.

resource "aws_vpc" "origin" {                       # the VPC
  cidr_block                       = "10.42.0.0/16" # private IPv4 range
  assign_generated_ipv6_cidr_block = true           # Amazon-provided IPv6 /56
  enable_dns_support               = true           # VPC DNS resolver on
  enable_dns_hostnames             = true           # instances get DNS names
  tags = {                                          # console labels
    Name = "footprintz-origin"                      # display name
  }                                                 # end of labels
}                                                   # end of the VPC

# The VPC's built-in security group, emptied: no ingress or egress rules.
resource "aws_default_security_group" "origin" { # manage the default group
  vpc_id = aws_vpc.origin.id                     # of the VPC above; no rule blocks = no rules
}                                                # end of the default group

resource "aws_subnet" "origin" {                                                     # the subnet
  vpc_id                          = aws_vpc.origin.id                                # in the VPC above
  availability_zone               = "us-east-2a"                                     # single AZ
  cidr_block                      = "10.42.1.0/24"                                   # IPv4 range
  ipv6_cidr_block                 = cidrsubnet(aws_vpc.origin.ipv6_cidr_block, 8, 1) # a /64 from the VPC's /56
  map_public_ip_on_launch         = false                                            # no auto public IPv4; the Elastic IP is attached instead
  assign_ipv6_address_on_creation = true                                             # instances get an IPv6 address
  tags = {                                                                           # console labels
    Name = "footprintz-origin"                                                       # display name
  }                                                                                  # end of labels
}                                                                                    # end of the subnet

resource "aws_internet_gateway" "origin" { # internet gateway
  vpc_id = aws_vpc.origin.id               # attached to the VPC above
  tags = {                                 # console labels
    Name = "footprintz-origin"             # display name
  }                                        # end of labels
}                                          # end of the gateway

resource "aws_route_table" "origin" {                # routes for the subnet
  vpc_id = aws_vpc.origin.id                         # in the VPC above
  route {                                            # IPv4 default route
    cidr_block = "0.0.0.0/0"                         # all IPv4 destinations
    gateway_id = aws_internet_gateway.origin.id      # via the internet gateway
  }                                                  # end of the IPv4 route
  route {                                            # IPv6 default route
    ipv6_cidr_block = "::/0"                         # all IPv6 destinations
    gateway_id      = aws_internet_gateway.origin.id # via the internet gateway
  }                                                  # end of the IPv6 route
  tags = {                                           # console labels
    Name = "footprintz-origin"                       # display name
  }                                                  # end of labels
}                                                    # end of the route table

resource "aws_route_table_association" "origin" { # bind the route table to the subnet
  subnet_id      = aws_subnet.origin.id           # the subnet above
  route_table_id = aws_route_table.origin.id      # the route table above
}                                                 # end of the association
