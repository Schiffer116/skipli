environment                   = "dev"
state_region                  = "ap-southeast-7"
production_account_id         = "077296715280"
local_administrator_arns      = ["arn:aws:iam::797848269974:user/iamadmin"]
production_administrator_arns = ["arn:aws:iam::077296715280:user/iamadmin"]

# The names of the DKIM records in the zone. They are public.
development_domain_key_tokens = [
  "ehomx44uck5czn2lzvsy65yo773nylnp",
  "exngq6hlgqpqcijx7o3oxwbbtswsbmn6",
  "wirhcq76zpktxivtwlodzfposqw3vvdq",
]
production_domain_key_tokens = [
  "cqy44shqe6f3ltuojhdx3duuyflri5cy",
  "kq52b6zjgralaoavg5yeca4ufk4r4veo",
  "uru4ttomb5v6cw4de6idkt5mlb77irem",
]

# The administrator that deployed before. The new role has made a deploy.
administrator_role_retained = false
