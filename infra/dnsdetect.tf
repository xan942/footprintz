# A Route 53 zone with no records: every name looked up under it gets NXDOMAIN,
# and each query (resolver IP, any EDNS client subnet) is logged to CloudWatch Logs.

# ── Zone ─────────────────────────────────────────────────────────────────────────

resource "aws_route53_zone" "dns" {                     # public hosted zone
  name    = "dns.${var.domain}"                         # dns.footprintz.fyi
  comment = "No records; queries are logged (OpenTofu)" # note shown in the console
}                                                       # end of the zone; Route 53 adds NS and SOA itself

# ── Delegation (Cloudflare) ──────────────────────────────────────────────────────

resource "cloudflare_dns_record" "dns_delegation" {              # one NS record per Route 53 name server
  count   = 4                                                    # Route 53 always gives a zone 4 name servers
  zone_id = data.cloudflare_zone.site.id                         # the footprintz.fyi zone (dns.tf)
  name    = "dns.${var.domain}"                                  # the subdomain being handed over
  type    = "NS"                                                 # name-server record: "ask these servers instead"
  content = aws_route53_zone.dns.name_servers[count.index]       # the nth name server of the zone above
  ttl     = 3600                                                 # 1 hour; delegations rarely change
  comment = "Delegates dns.${var.domain} to Route 53 (OpenTofu)" # Cloudflare record note
}                                                                # end of the records; no DS record, so the child zone is unsigned

# ── Query log ────────────────────────────────────────────────────────────────────

data "aws_caller_identity" "current" {} # this account's ID, for the policy condition below

resource "aws_cloudwatch_log_group" "dns" {            # where Route 53 writes the query lines
  provider          = aws.us_east_1                    # Route 53 query logs must go to us-east-1
  name              = "/aws/route53/dns.${var.domain}" # /aws/route53/dns.footprintz.fyi
  retention_in_days = 1                                # delete lines after 1 day, the shortest CloudWatch allows
}                                                      # end of the log group

data "aws_iam_policy_document" "dns_query_log" {                                  # who may write into the log group
  statement {                                                                     # one rule
    actions   = ["logs:CreateLogStream", "logs:PutLogEvents"]                     # make streams and write lines; nothing else
    resources = ["${aws_cloudwatch_log_group.dns.arn}:*"]                         # only streams inside this log group
    principals {                                                                  # who the rule is about
      type        = "Service"                                                     # an AWS service
      identifiers = ["route53.amazonaws.com"]                                     # Route 53
    }                                                                             # end of "who"
    condition {                                                                   # extra check 1
      test     = "StringEquals"                                                   # exact match
      variable = "aws:SourceAccount"                                              # the account Route 53 is acting for
      values   = [data.aws_caller_identity.current.account_id]                    # must be this account
    }                                                                             # end of check 1
    condition {                                                                   # extra check 2
      test     = "ArnLike"                                                        # ARN match
      variable = "aws:SourceArn"                                                  # the resource Route 53 is acting for
      values   = ["arn:aws:route53:::hostedzone/${aws_route53_zone.dns.zone_id}"] # must be this zone
    }                                                                             # end of check 2
  }                                                                               # end of the rule
}                                                                                 # end of the policy

resource "aws_cloudwatch_log_resource_policy" "dns_query_log" {     # attaches the policy to CloudWatch Logs
  provider        = aws.us_east_1                                   # same region as the log group
  policy_name     = "footprintz-route53-query-log"                  # its name
  policy_document = data.aws_iam_policy_document.dns_query_log.json # the policy above
}                                                                   # end of the resource policy

resource "aws_route53_query_log" "dns" {                                        # turns on query logging for the zone
  zone_id                  = aws_route53_zone.dns.zone_id                       # the zone above
  cloudwatch_log_group_arn = aws_cloudwatch_log_group.dns.arn                   # into the log group above
  depends_on               = [aws_cloudwatch_log_resource_policy.dns_query_log] # Route 53 checks it may write before accepting
}                                                                               # end of the query logging config

# ── Read access for the origin ───────────────────────────────────────────────────

data "aws_iam_policy_document" "origin_dnslog" {                                            # what the origin role may do with the query log
  statement {                                                                               # one rule
    actions   = ["logs:FilterLogEvents"]                                                    # search the log's lines; no writes, no deletes
    resources = [aws_cloudwatch_log_group.dns.arn, "${aws_cloudwatch_log_group.dns.arn}:*"] # this log group only, in both ARN forms
  }                                                                                         # end of the rule
}                                                                                           # end of the policy

resource "aws_iam_role_policy" "origin_dnslog" {           # inline policy on the origin role
  name   = "read-dns-query-log"                            # policy name
  role   = aws_iam_role.origin.id                          # the role from security.tf
  policy = data.aws_iam_policy_document.origin_dnslog.json # the policy above
}                                                          # end of the inline policy
