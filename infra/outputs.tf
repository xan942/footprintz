# Used by the deploy commands (Phase 4 Step 5):
#   aws s3 sync site/ "s3://$(tofu -chdir=infra output -raw site_bucket)" --delete
#   aws cloudfront create-invalidation --distribution-id "$(tofu -chdir=infra output -raw distribution_id)" --paths "/*"

output "site_bucket" {
  description = "S3 bucket that holds site/"
  value       = aws_s3_bucket.site.bucket
}

output "distribution_id" {
  description = "CloudFront distribution ID (for invalidations)"
  value       = aws_cloudfront_distribution.site.id
}

output "ipv4_distribution_id" {
  description = "CloudFront distribution ID of the IPv4-only /ip endpoint"
  value       = aws_cloudfront_distribution.ipv4.id
}

output "distribution_domain" {
  description = "CloudFront domain the DNS records point at"
  value       = aws_cloudfront_distribution.site.domain_name
}

output "deploy_role_arn" {                                                                        # print this value after every apply
  description = "Role GitHub Actions assumes to deploy site/ (repo variable AWS_DEPLOY_ROLE_ARN)" # what it is and where it goes
  value       = aws_iam_role.deploy.arn                                                           # the deploy role's full AWS name (ARN)
}                                                                                                 # end of the output

output "api_function_url" {                                                         # Phase 5A
  description = "The API function's own URL (a direct call should get 403; Step 6)" # what it is
  value       = aws_lambda_function_url.api.function_url                            # e.g. https://….lambda-url.us-east-2.on.aws/
}                                                                                   # end of the output

output "scores_table" {                                      # Phase 5A
  description = "DynamoDB table for the Pachinko scoreboard" # what it is
  value       = aws_dynamodb_table.scores.name               # footprintz-scores
}                                                            # end of the output

output "pachinko_deploy_role_arn" {                                                          # Pachinko Phase 3
  description = "Role the pachinko repo's workflow assumes (its secret AWS_DEPLOY_ROLE_ARN)" # what it is and where it goes
  value       = aws_iam_role.pachinko_deploy.arn                                             # the role's full AWS name (ARN)
}                                                                                            # end of the output

output "instance_id" {                                                       # origin instance ID
  description = "Origin server instance ID (aws ssm start-session --target)" # output description
  value       = aws_instance.origin.id                                       # i-…
}                                                                            # end of the output

output "elastic_ip" {                                                                     # origin public IPv4
  description = "Origin server public IPv4 (footprintz-certbot token's Client IP filter)" # output description
  value       = aws_eip.origin.public_ip                                                  # the Elastic IP
}                                                                                         # end of the output

output "origin_secret" {                                    # X-Origin-Verify value
  description = "X-Origin-Verify value for the nginx vhost" # output description
  value       = random_password.origin_secret.result        # the secret
  sensitive   = true                                        # hidden in plan/apply output; read with output -raw
}                                                           # end of the output

output "builds_bucket" {                                            # private builds bucket
  description = "S3 bucket the origin server downloads builds from" # output description
  value       = aws_s3_bucket.builds.bucket                         # footprintz-origin-builds-…
}                                                                   # end of the output

output "weather_deploy_role_arn" {                                                          # the weather repo's deploy role
  description = "Role the weather repo's workflow assumes (its secret AWS_DEPLOY_ROLE_ARN)" # what it is and where it goes
  value       = aws_iam_role.weather_deploy.arn                                             # the role's full AWS name (ARN)
}                                                                                           # end of the output
