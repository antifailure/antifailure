"""The parts of the service that decide something before the database is asked."""

import json

import pytest

from config.settings import _database_from_url
from orders.views import MAX_TOTAL_CENTS


def post_order(client, body):
    return client.post("/orders", data=body, content_type="application/json")


def test_a_body_that_is_not_json_is_refused(client):
    response = post_order(client, "{not json")
    assert response.status_code == 400
    assert response.json() == {"error": "body is not JSON"}


@pytest.mark.parametrize(
    "order",
    [
        {},
        {"customer_id": 1},
        {"total_cents": 500},
        {"customer_id": "1", "total_cents": 500},
        {"customer_id": 1, "total_cents": 0},
        {"customer_id": 1, "total_cents": -500},
        {"customer_id": 1, "total_cents": MAX_TOTAL_CENTS + 1},
        # Python counts True as an integer. An order must not.
        {"customer_id": True, "total_cents": True},
    ],
)
def test_an_order_that_makes_no_sense_never_reaches_the_database(client, order):
    response = post_order(client, json.dumps(order))
    assert response.status_code == 422
    assert "positive total_cents" in response.json()["error"]


def test_orders_are_only_created_by_post(client):
    assert client.get("/orders").status_code == 405


def test_the_database_address_is_read_whole():
    settings = _database_from_url("postgresql://app:secret@db.internal:6432/orders")
    assert settings["HOST"] == "db.internal"
    assert settings["PORT"] == "6432"
    assert settings["USER"] == "app"
    assert settings["PASSWORD"] == "secret"
    assert settings["NAME"] == "orders"


def test_the_database_port_defaults_to_postgres():
    assert _database_from_url("postgresql://app@db/orders")["PORT"] == "5432"
