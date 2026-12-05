# Private bucket for builds the origin server installs (the signals API binary).
# War-Rig uploads with the footprintz SSO profile; the origin's role may only read objects.

resource "aws_s3_bucket" "builds" {                                  # the bucket
  bucket = "footprintz-origin-builds-${random_id.bucket_suffix.hex}" # same random suffix as the site bucket (storage.tf)
}                                                                    # end of the bucket

resource "aws_s3_bucket_public_access_block" "builds" { # block every form of public access
  bucket                  = aws_s3_bucket.builds.id     # on the bucket above
  block_public_acls       = true                        # refuse public ACLs
  block_public_policy     = true                        # refuse a public bucket policy
  ignore_public_acls      = true                        # ignore any that exist
  restrict_public_buckets = true                        # only AWS principals in this account
}                                                       # end of the block

resource "aws_s3_bucket_ownership_controls" "builds" { # ACLs off: policies alone decide access
  bucket = aws_s3_bucket.builds.id                     # on the bucket above
  rule {                                               # one rule
    object_ownership = "BucketOwnerEnforced"           # the account owns every object
  }                                                    # end of the rule
}                                                      # end of the controls

resource "aws_s3_bucket_server_side_encryption_configuration" "builds" { # encryption at rest
  bucket = aws_s3_bucket.builds.id                                       # on the bucket above
  rule {                                                                 # one rule
    apply_server_side_encryption_by_default {                            # default for new objects
      sse_algorithm = "AES256"                                           # SSE-S3: S3-managed keys, no KMS charge
    }                                                                    # end of the default
  }                                                                      # end of the rule
}                                                                        # end of the encryption

resource "aws_s3_bucket_versioning" "builds" { # keep earlier uploads
  bucket = aws_s3_bucket.builds.id             # on the bucket above
  versioning_configuration {                   # settings
    status = "Enabled"                         # each upload makes a new version, so a bad build can be rolled back
  }                                            # end of the settings
}                                              # end of the versioning

resource "aws_s3_bucket_lifecycle_configuration" "builds" { # clean-up rules
  bucket = aws_s3_bucket.builds.id                          # on the bucket above
  rule {                                                    # one rule
    id     = "expire-old-builds"                            # rule name
    status = "Enabled"                                      # active
    filter {}                                               # every object
    noncurrent_version_expiration {                         # replaced versions
      noncurrent_days = 30                                  # deleted 30 days after being replaced
    }                                                       # end of the expiry
    abort_incomplete_multipart_upload {                     # uploads that broke off halfway
      days_after_initiation = 1                             # cleaned up after a day
    }                                                       # end of the abort rule
  }                                                         # end of the rule
  depends_on = [aws_s3_bucket_versioning.builds]            # versioning must exist before rules about versions
}                                                           # end of the rules

data "aws_iam_policy_document" "builds_bucket" {                            # bucket policy
  statement {                                                               # one statement
    sid       = "DenyInsecureTransport"                                     # its name
    effect    = "Deny"                                                      # refuse
    actions   = ["s3:*"]                                                    # every S3 action
    resources = [aws_s3_bucket.builds.arn, "${aws_s3_bucket.builds.arn}/*"] # on the bucket and its objects
    principals {                                                            # from
      type        = "*"                                                     # anyone
      identifiers = ["*"]                                                   # at all
    }                                                                       # end of principals
    condition {                                                             # when
      test     = "Bool"                                                     # a true/false test
      variable = "aws:SecureTransport"                                      # was the request over TLS?
      values   = ["false"]                                                  # no -> refused
    }                                                                       # end of the condition
  }                                                                         # end of the statement
}                                                                           # end of the policy

resource "aws_s3_bucket_policy" "builds" {                     # attach the policy
  bucket     = aws_s3_bucket.builds.id                         # to the bucket above
  policy     = data.aws_iam_policy_document.builds_bucket.json # the policy above
  depends_on = [aws_s3_bucket_public_access_block.builds]      # public access block first
}                                                              # end of the attachment

data "aws_iam_policy_document" "origin_builds" {  # what the origin role may do here
  statement {                                     # one statement
    actions   = ["s3:GetObject"]                  # download objects
    resources = ["${aws_s3_bucket.builds.arn}/*"] # in this bucket only
  }                                               # end of the statement
}                                                 # end of the policy

resource "aws_iam_role_policy" "origin_builds" {           # inline policy on the origin role
  name   = "read-builds"                                   # policy name
  role   = aws_iam_role.origin.id                          # the role from security.tf
  policy = data.aws_iam_policy_document.origin_builds.json # the policy above
}                                                          # end of the inline policy
