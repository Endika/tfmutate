# Example settings. The nearest .tfmutate.hcl wins, so this file is used for
# examples/basic and any file further up is ignored.
operators   = ["core"]
equivalents = "equivalents.txt"
timeout     = "5m"

# Operator blocks turn single operators on or off and change their lists; see
# `tfmutate --list-operators`. For example:
#
# operator "open_cidr" {            # opt-in operator, runs even in group core
#   enabled = true
# }
# operator "flip_bool" {
#   attributes_extra = ["my_flag"]
# }
