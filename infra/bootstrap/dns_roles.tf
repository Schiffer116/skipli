# The zone is in the Development account and both environments have records in
# it. Each writes only its own names, and neither writes the zone's own name nor
# _dmarc, which main.tf manages.
locals {
  development_account_id = local.is_dev ? local.account_id : var.development_account_id
  development_iam        = "arn:aws:iam::${local.development_account_id}"
  production_iam         = "arn:aws:iam::${var.production_account_id}"

  development_domain = "dev.skipli.${var.hosted_zone}"
  production_domain  = "skipli.${var.hosted_zone}"

  # Certificate validation is at _<token>.<domain>, E2E mail at e2e.<domain>.
  # Production's pattern would also match names below Development's domain.
  dns_writers = {
    SkipliDnsDevelopment = {
      principals = concat(["${local.development_iam}:role/GithubApplyRole"], var.local_administrator_arns)
      names = concat(
        [local.development_domain, "*.${local.development_domain}"],
        [for token in var.development_domain_key_tokens : "${token}._domainkey.${var.hosted_zone}"],
      )
      excluded_names = []
      types          = ["A", "CNAME", "MX"]
    }
    SkipliDnsProduction = {
      principals = concat(["${local.production_iam}:role/GithubApplyRole"], var.production_administrator_arns)
      names = concat(
        [local.production_domain, "_*.${local.production_domain}"],
        [for token in var.production_domain_key_tokens : "${token}._domainkey.${var.hosted_zone}"],
      )
      excluded_names = ["*.${local.development_domain}"]
      types          = ["A", "CNAME"]
    }
  }

  # Terraform plans with the reading role, also in an apply.
  dns_readers = concat(
    [
      "${local.development_iam}:role/GithubApplyRole",
      "${local.production_iam}:role/GithubApplyRole",
      "${local.production_iam}:role/GithubPlanRole",
    ],
    var.local_administrator_arns,
    var.production_administrator_arns,
  )

  dns_role_principals = merge(
    { for name, writer in local.dns_writers : name => writer.principals },
    { SkipliDnsRead = local.dns_readers },
  )
}

# A condition names the roles, not the principal: AWS refuses a principal that
# does not exist yet, and Production's roles are created later.
data "aws_iam_policy_document" "environment_dns_trust" {
  for_each = local.is_dev ? local.dns_role_principals : {}
  statement {
    actions = ["sts:AssumeRole"]
    principals {
      type        = "AWS"
      identifiers = [for account in distinct([for arn in each.value : split(":", arn)[4]]) : "arn:aws:iam::${account}:root"]
    }
    condition {
      test     = "ArnEquals"
      variable = "aws:PrincipalArn"
      values   = each.value
    }
  }
}

resource "aws_iam_role" "environment_dns" {
  for_each           = data.aws_iam_policy_document.environment_dns_trust
  name               = each.key
  assume_role_policy = each.value.json
}

data "aws_iam_policy_document" "dns_read" {
  count = local.is_dev ? 1 : 0
  statement {
    actions   = ["route53:GetHostedZone", "route53:ListResourceRecordSets", "route53:ListTagsForResource"]
    resources = [data.aws_route53_zone.zone[0].arn]
  }
  statement {
    actions   = ["route53:GetChange"]
    resources = ["arn:aws:route53:::change/*"]
  }
  # AWS lets no resource be named for these.
  statement {
    actions   = ["route53:ListHostedZones", "route53:ListHostedZonesByName"]
    resources = ["*"]
  }
}

resource "aws_iam_role_policy" "dns_read" {
  for_each = aws_iam_role.environment_dns
  name     = "SkipliDnsRead"
  role     = each.value.id
  policy   = data.aws_iam_policy_document.dns_read[0].json
}

data "aws_iam_policy_document" "dns_write" {
  for_each = local.is_dev ? local.dns_writers : {}
  statement {
    actions   = ["route53:ChangeResourceRecordSets"]
    resources = [data.aws_route53_zone.zone[0].arn]
    condition {
      test     = "ForAllValues:StringLike"
      variable = "route53:ChangeResourceRecordSetsNormalizedRecordNames"
      values   = each.value.names
    }
    dynamic "condition" {
      for_each = length(each.value.excluded_names) > 0 ? [1] : []
      content {
        test     = "ForAllValues:StringNotLike"
        variable = "route53:ChangeResourceRecordSetsNormalizedRecordNames"
        values   = each.value.excluded_names
      }
    }
    condition {
      test     = "ForAllValues:StringEquals"
      variable = "route53:ChangeResourceRecordSetsRecordTypes"
      values   = each.value.types
    }
    # ForAllValues is also true when the request names nothing.
    condition {
      test     = "Null"
      variable = "route53:ChangeResourceRecordSetsNormalizedRecordNames"
      values   = ["false"]
    }
  }
}

resource "aws_iam_role_policy" "dns_write" {
  for_each = data.aws_iam_policy_document.dns_write
  name     = "SkipliDnsWrite"
  role     = aws_iam_role.environment_dns[each.key].id
  policy   = each.value.json
}
