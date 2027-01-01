# A private environment answers only devices that have opened its private link
# once. The link sets a cookie, and the CloudFront functions refuse requests
# without it before the cache, S3 and the API. Production has no link and is
# public.
locals {
  private_link_count = var.private_link_version == null ? 0 : 1
  private_link_path  = "/api/private-link"

  access_cookie            = "__Host-private-access"
  access_cookie_attributes = "Path=/; Secure; HttpOnly; SameSite=Lax; Max-Age=34560000" # 400 days

  # Plans print the functions' code, so it holds only a hash. The key is 43
  # random characters, which a hash does not help to guess.
  access_key_hash = one([for key in random_password.access_key : nonsensitive(sha256(key.result))])

  # A 503, because on a 403 or 404 the app discards waiting changes and saved
  # boards.
  refusal = jsonencode({
    statusCode        = 503
    statusDescription = "Service Unavailable"
    headers = {
      "cache-control" = { value = "no-store" }
      "content-type"  = { value = "text/plain" }
    }
    body = "This site is private. Open its private link on this device.\n"
  })

  # Inserted into each viewer request function. Empty for a public environment,
  # so that the code of its functions stays as it is.
  refuse_without_cookie = var.public_access ? "" : <<-EOF
    var key = (req.cookies || {})['${local.access_cookie}'];
    if (!key || require('crypto').createHash('sha256').update(key.value).digest('hex') !== '${local.access_key_hash}') return ${local.refusal};
  EOF
}

resource "random_password" "access_key" {
  count   = local.private_link_count
  length  = 43
  special = false
  keepers = { version = var.private_link_version }
}

# CloudFront sends it to the API, so that the API can refuse what reached a
# Gateway address directly (api/cmd/skipli/origin.go).
resource "random_password" "origin_secret" {
  count   = local.private_link_count
  length  = 43
  special = false
}

# The link is under /api/ because the service worker answers every other page
# load itself, so the link would never reach CloudFront.
resource "aws_cloudfront_function" "private_access" {
  count   = local.private_link_count
  name    = "PrivateAccess"
  runtime = "cloudfront-js-2.0"
  publish = true
  code    = <<-EOF
    function handler(event) {
      var req = event.request;
      if (req.uri === '${local.private_link_path}') {
        var given = req.querystring.key;
        if (!given || require('crypto').createHash('sha256').update(given.value).digest('hex') !== '${local.access_key_hash}') return ${local.refusal};
        return {
          statusCode: 302,
          statusDescription: 'Found',
          headers: { location: { value: '/' }, 'cache-control': { value: 'no-store' }, 'referrer-policy': { value: 'no-referrer' } },
          cookies: { '${local.access_cookie}': { value: given.value, attributes: '${local.access_cookie_attributes}' } }
        };
      }
      ${local.refuse_without_cookie}
      if (req.cookies) delete req.cookies['${local.access_cookie}'];
      return req;
    }
  EOF

  # CloudFront refuses to delete a function that it still uses.
  lifecycle {
    create_before_destroy = true
  }
}

# Browsers keep a cookie for at most 400 days, and some for less, so each load of
# the app starts that time again. A replaced key is left to expire.
resource "aws_cloudfront_function" "renew_access" {
  count   = local.private_link_count
  name    = "RenewAccess"
  runtime = "cloudfront-js-2.0"
  publish = true
  code    = <<-EOF
    function handler(event) {
      var res = event.response;
      var key = (event.request.cookies || {})['${local.access_cookie}'];
      if (!key || require('crypto').createHash('sha256').update(key.value).digest('hex') !== '${local.access_key_hash}') return res;
      res.cookies = res.cookies || {};
      res.cookies['${local.access_cookie}'] = { value: key.value, attributes: '${local.access_cookie_attributes}' };
      return res;
    }
  EOF

  lifecycle {
    create_before_destroy = true
  }
}

output "private_link" {
  value     = one([for key in random_password.access_key : "https://${var.ui_domain}${local.private_link_path}?key=${key.result}"])
  sensitive = true
}
