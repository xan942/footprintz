# ACM certificate, the two CloudFront distributions and their CloudFront Functions.
#
# Two distributions: "site" (dual-stack) serves footprintz.fyi, and "ipv4" serves only
# /ip on ipv4.footprintz.fyi with IPv6 turned off. CloudFront then publishes no AAAA
# records for it, so a browser can only reach it over IPv4. The site asks both, so the
# report can show the IPv4 and IPv6 addresses as separate lines.
#
# Free flat-rate plan compatibility: cache *policies* only (no legacy
# forwarded_values), AWS-managed policies only, no access logs. The plan itself and
# its WAF rules are set in the console (Phase 4 Step 4), hence ignore_changes below.

# ── Certificate ──────────────────────────────────────────────────────────

resource "aws_acm_certificate" "site" {
  provider = aws.us_east_1 # CloudFront only accepts us-east-1 certificates

  domain_name               = var.domain
  subject_alternative_names = ["www.${var.domain}", "ipv4.${var.domain}"]
  validation_method         = "DNS"
  key_algorithm             = "EC_prime256v1" # smaller, faster handshakes than RSA 2048 (gitleaks:allow — algorithm name, not a key)

  lifecycle {
    create_before_destroy = true
  }
}

# Waits until ACM sees the validation CNAMEs (dns.tf) and issues the certificate.
resource "aws_acm_certificate_validation" "site" {
  provider = aws.us_east_1

  certificate_arn         = aws_acm_certificate.site.arn
  validation_record_fqdns = [for r in cloudflare_dns_record.acm_validation : r.name]
}

# ── Functions ────────────────────────────────────────────────────────────

# Viewer request on the default behaviour: www.footprintz.fyi → 301 → footprintz.fyi.
resource "aws_cloudfront_function" "www_redirect" {
  name    = "footprintz-www-redirect"
  runtime = "cloudfront-js-2.0"
  comment = "Redirect www to the apex"
  publish = true
  code    = file("${path.module}/functions/www-redirect.js")
}

# Viewer request on /ip (both distributions): answers with the visitor's IP; the
# request never reaches S3. Any other path gets a 404.
resource "aws_cloudfront_function" "ip" {
  name    = "footprintz-ip"
  runtime = "cloudfront-js-2.0"
  comment = "Return the viewer IP as text/plain, uncached; 404 elsewhere"
  publish = true
  code    = file("${path.module}/functions/ip.js")
}

# Viewer response on the default and /api/* behaviours of the site distribution: CSP, HSTS and the
# other security headers. Not attached to /ip or to the ipv4 distribution: every
# response there comes from ip.js, and CloudFront skips viewer-response functions for
# function-generated responses, so attaching it would do nothing.
resource "aws_cloudfront_function" "security_headers" {
  name    = "footprintz-security-headers"
  runtime = "cloudfront-js-2.0"
  comment = "Add CSP, HSTS and other security headers"
  publish = true
  code    = file("${path.module}/functions/security-headers.js")
}

# ── Managed cache policies ───────────────────────────────────────────────

data "aws_cloudfront_cache_policy" "caching_optimized" {
  name = "Managed-CachingOptimized"
}

data "aws_cloudfront_cache_policy" "caching_disabled" {
  name = "Managed-CachingDisabled"
}

# Forwards the viewer's headers, query string and cookies to the API, but not Host:  # what the policy does
# a function URL answers only to its own host name, so the viewer's Host would break it. # why Host is left out
data "aws_cloudfront_origin_request_policy" "all_viewer_except_host" { # look up the AWS-managed policy
  name = "Managed-AllViewerExceptHostHeader"                           # by its name
}                                                                      # end of the lookup

# ── Origin secret ────────────────────────────────────────────────────────

# Sent by CloudFront as X-Origin-Verify on every request to the EC2 origin; nginx rejects
# requests without it. Stored only in state; read with: tofu output -raw origin_secret
resource "random_password" "origin_secret" { # generated once, kept in state
  length  = 48                               # characters
  special = false                            # alphanumeric only (header- and nginx-safe)
}                                            # end of the secret

# ── Distribution ─────────────────────────────────────────────────────────

resource "aws_cloudfront_origin_access_control" "site" {
  name                              = "footprintz-site"
  description                       = "CloudFront reads the private site bucket"
  origin_access_control_origin_type = "s3"
  signing_behavior                  = "always"
  signing_protocol                  = "sigv4"
}

resource "aws_cloudfront_origin_access_control" "api" {                                   # how CloudFront proves itself to the API (Phase 5A)
  name                              = "footprintz-api"                                    # its name in the console
  description                       = "CloudFront signs requests to the API function URL" # a note in the console
  origin_access_control_origin_type = "lambda"                                            # the origin is a Lambda function URL
  signing_behavior                  = "always"                                            # sign every request
  signing_protocol                  = "sigv4"                                             # AWS Signature Version 4
}                                                                                         # end of the access control

resource "aws_cloudfront_distribution" "site" {
  enabled             = true
  comment             = "footprintz.fyi"
  aliases             = [var.domain, "www.${var.domain}"]
  default_root_object = "index.html" # only for "/"; keep the site flat (privacy.html)
  http_version        = "http2and3"
  is_ipv6_enabled     = true
  price_class         = "PriceClass_All" # the Free flat-rate plan sets this; all edges, no per-region pricing

  origin {
    origin_id                = "s3-site"
    domain_name              = aws_s3_bucket.site.bucket_regional_domain_name
    origin_access_control_id = aws_cloudfront_origin_access_control.site.id
  }

  origin {                                                                             # the API (Phase 5A, api.tf)
    origin_id                = "lambda-api"                                            # name the /api/* behaviour points at
    domain_name              = split("/", aws_lambda_function_url.api.function_url)[2] # host only: "https://HOST/" split on "/" → [2]
    origin_access_control_id = aws_cloudfront_origin_access_control.api.id             # sign requests with the API's OAC

    custom_origin_config {                  # a function URL is a plain HTTPS origin, not S3
      http_port              = 80           # required, never used
      https_port             = 443          # the URL's port
      origin_protocol_policy = "https-only" # CloudFront → Lambda only over HTTPS
      origin_ssl_protocols   = ["TLSv1.2"]  # TLS 1.2 or newer
    }                                       # end of the origin settings
  }                                         # end of the API origin

  origin {                               # the EC2 origin (compute.tf)
    origin_id   = "ec2-origin"           # referenced by the /signals/* behaviour
    domain_name = "origin.${var.domain}" # DNS name from dns.tf; must match the origin's TLS certificate

    custom_header {                                # header added to every origin request
      name  = "X-Origin-Verify"                    # checked by nginx
      value = random_password.origin_secret.result # the secret above
    }                                              # end of the header

    custom_origin_config {                  # custom (non-S3) origin
      http_port              = 80           # required field, unused
      https_port             = 443          # origin HTTPS port
      origin_protocol_policy = "https-only" # HTTPS to the origin only
      origin_ssl_protocols   = ["TLSv1.2"]  # minimum TLS version to the origin
    }                                       # end of the origin settings
  }                                         # end of the EC2 origin

  default_cache_behavior {
    target_origin_id       = "s3-site"
    viewer_protocol_policy = "redirect-to-https"
    allowed_methods        = ["GET", "HEAD"]
    cached_methods         = ["GET", "HEAD"]
    compress               = true
    cache_policy_id        = data.aws_cloudfront_cache_policy.caching_optimized.id

    function_association {
      event_type   = "viewer-request"
      function_arn = aws_cloudfront_function.www_redirect.arn
    }

    function_association {
      event_type   = "viewer-response"
      function_arn = aws_cloudfront_function.security_headers.arn
    }
  }

  ordered_cache_behavior {
    path_pattern           = "/ip"
    target_origin_id       = "s3-site" # required, but ip.js answers before the origin
    viewer_protocol_policy = "redirect-to-https"
    allowed_methods        = ["GET", "HEAD"]
    cached_methods         = ["GET", "HEAD"]
    compress               = true
    cache_policy_id        = data.aws_cloudfront_cache_policy.caching_disabled.id

    function_association {
      event_type   = "viewer-request"
      function_arn = aws_cloudfront_function.ip.arn
    }
  }

  ordered_cache_behavior {                                                                         # /api/* → the Lambda data API (Phase 5A)
    path_pattern             = "/api/*"                                                            # every path under /api/
    target_origin_id         = "lambda-api"                                                        # the API origin above
    viewer_protocol_policy   = "https-only"                                                        # refuse plain HTTP: a redirect would drop a POST body
    allowed_methods          = ["DELETE", "GET", "HEAD", "OPTIONS", "PATCH", "POST", "PUT"]        # all seven: the only set that includes POST
    cached_methods           = ["GET", "HEAD"]                                                     # required; nothing is cached anyway
    compress                 = false                                                               # CachingDisabled can't compress; the JSON is tiny
    cache_policy_id          = data.aws_cloudfront_cache_policy.caching_disabled.id                # never cache: scores change
    origin_request_policy_id = data.aws_cloudfront_origin_request_policy.all_viewer_except_host.id # forward everything but Host

    function_association {                                        # add the security headers to API answers too
      event_type   = "viewer-response"                            # on the way back to the browser
      function_arn = aws_cloudfront_function.security_headers.arn # same function as the pages (skipped for 4xx/5xx)
    }                                                             # end of the function
  }                                                               # end of the /api/* behaviour

  ordered_cache_behavior {                                                                         # /signals/* → the EC2 origin
    path_pattern             = "/signals/*"                                                        # paths under /signals/
    target_origin_id         = "ec2-origin"                                                        # the EC2 origin above
    viewer_protocol_policy   = "https-only"                                                        # reject plain HTTP
    allowed_methods          = ["GET", "HEAD"]                                                     # read-only methods
    cached_methods           = ["GET", "HEAD"]                                                     # required field
    compress                 = false                                                               # CachingDisabled doesn't allow compression
    cache_policy_id          = data.aws_cloudfront_cache_policy.caching_disabled.id                # no caching: responses are per viewer
    origin_request_policy_id = data.aws_cloudfront_origin_request_policy.all_viewer_except_host.id # forward viewer headers; Host becomes the origin's name

    function_association {                                        # viewer-response function
      event_type   = "viewer-response"                            # runs on responses to the viewer
      function_arn = aws_cloudfront_function.security_headers.arn # adds the security headers
    }                                                             # end of the function
  }                                                               # end of the /signals/* behaviour

  # The bucket can't be listed, so a missing file is a 403: serve /404.html as a real 404.
  custom_error_response {
    error_code            = 403
    response_code         = 404
    response_page_path    = "/404.html"
    error_caching_min_ttl = 60
  }

  restrictions {
    geo_restriction {
      restriction_type = "none" # no country blocking: it would also block VPN and Tor exits
    }
  }

  viewer_certificate {
    acm_certificate_arn      = aws_acm_certificate_validation.site.certificate_arn
    ssl_support_method       = "sni-only"
    minimum_protocol_version = "TLSv1.2_2021"
  }

  # The Free plan's web ACL is attached in the console (Step 4); don't let apply remove it.
  lifecycle {
    ignore_changes = [web_acl_id]
  }
}

# IPv4-only endpoint: ipv4.footprintz.fyi/ip. The function answers every request, so
# the origin is never reached (the bucket policy doesn't admit this distribution).
resource "aws_cloudfront_distribution" "ipv4" {
  enabled         = true
  comment         = "ipv4.footprintz.fyi (IPv4-only /ip)"
  aliases         = ["ipv4.${var.domain}"]
  http_version    = "http2and3"
  is_ipv6_enabled = false            # the point of this distribution: no AAAA records
  price_class     = "PriceClass_All" # what the Free flat-rate plan sets

  origin {
    origin_id                = "s3-site" # required by CloudFront; never used
    domain_name              = aws_s3_bucket.site.bucket_regional_domain_name
    origin_access_control_id = aws_cloudfront_origin_access_control.site.id
  }

  default_cache_behavior {
    target_origin_id       = "s3-site"
    viewer_protocol_policy = "redirect-to-https"
    allowed_methods        = ["GET", "HEAD"]
    cached_methods         = ["GET", "HEAD"]
    compress               = true
    cache_policy_id        = data.aws_cloudfront_cache_policy.caching_disabled.id

    function_association {
      event_type   = "viewer-request"
      function_arn = aws_cloudfront_function.ip.arn
    }
  }

  restrictions {
    geo_restriction {
      restriction_type = "none"
    }
  }

  viewer_certificate {
    acm_certificate_arn      = aws_acm_certificate_validation.site.certificate_arn
    ssl_support_method       = "sni-only"
    minimum_protocol_version = "TLSv1.2_2021"
  }

  lifecycle {
    ignore_changes = [web_acl_id]
  }
}
