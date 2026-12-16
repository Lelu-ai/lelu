"""Number and boolean resource values are sent as the strings the engine uses."""

import pytest
from pydantic import ValidationError

from auth_pe.models import AgentAuthRequest, AuthorizeRequest


def test_scalars_become_strings() -> None:
    req = AuthorizeRequest(
        tool="refund",
        resource={"id": "inv-7", "n": 100, "f": 100.0, "d": 0.5, "small": 1e-7, "t": True},
    )
    assert req.resource == {
        "id": "inv-7", "n": "100", "f": "100", "d": "0.5", "small": "0.0000001", "t": "true",
    }
    assert AgentAuthRequest(actor="a", action="b", resource={"n": 1}).resource == {"n": "1"}


@pytest.mark.parametrize("value", [{"x": 1}, [1], None, float("nan"), float("inf")])
def test_other_values_are_rejected(value: object) -> None:
    with pytest.raises(ValidationError):
        AuthorizeRequest(tool="refund", resource={"n": value})
