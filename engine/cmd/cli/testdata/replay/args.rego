package lelu.authz

import rego.v1

default allow := false

allow if {
	input.action == "refund_payment"
	input.args.amount <= 50
}

allow if startswith(input.action, "read_")
