"""A small order service: FastAPI, SQLAlchemy with psycopg 3, redis-py, requests and httpx."""

import json
import os

import httpx
import redis
import requests
from fastapi import FastAPI, HTTPException, Response
from pydantic import BaseModel
from sqlalchemy import create_engine, delete, select
from sqlalchemy.orm import DeclarativeBase, Mapped, Session, mapped_column

# SQLAlchemy wants the driver in the scheme.
url = "postgresql+psycopg://" + os.environ["DATABASE_URL"].split("://", 1)[1]
engine = create_engine(url)
cache = redis.Redis.from_url(os.environ["REDIS_URL"], decode_responses=True)


class Base(DeclarativeBase):
    pass


class Order(Base):
    __tablename__ = "orders"
    id: Mapped[int] = mapped_column(primary_key=True)
    sku: Mapped[str]
    quantity: Mapped[int]
    status: Mapped[str]

    def view(self):
        return {"id": self.id, "sku": self.sku, "quantity": self.quantity, "status": self.status}


class Audit(Base):
    __tablename__ = "audit"
    id: Mapped[int] = mapped_column(primary_key=True)
    order_id: Mapped[int]
    action: Mapped[str]


class NewOrder(BaseModel):
    sku: str
    quantity: int


def charge(order, amount):
    res = requests.post(os.environ["PAYMENTS_URL"] + "/charges", json={"order": order, "amount": amount}, timeout=10)
    res.raise_for_status()
    return res.json()


def audit(db, order, action):
    db.add(Audit(order_id=order, action=action))


app = FastAPI()


@app.get("/healthz")
def healthz():
    with Session(engine) as db:
        db.execute(select(1))


@app.post("/orders", status_code=201)
def create(new: NewOrder):
    with Session(engine) as db, db.begin():
        order = Order(sku=new.sku, quantity=new.quantity, status="new")
        db.add(order)
        db.flush()
        order.status = charge(order.id, order.quantity * 500)["status"]
        httpx.post(os.environ["EVENTS_URL"] + "/events", json={"order": order.id, "event": "created"}).raise_for_status()
        audit(db, order.id, "created")
        return order.view()


@app.get("/orders")
def list_orders():
    with Session(engine) as db:
        return [o.view() for o in db.scalars(select(Order).order_by(Order.id))]


@app.get("/orders/{order_id}")
def get(order_id: int):
    key = f"order:{order_id}"
    if cached := cache.get(key):
        return json.loads(cached)
    with Session(engine) as db:
        order = db.get(Order, order_id)
        if order is None:
            raise HTTPException(404)
        cache.set(key, json.dumps(order.view()), ex=60)
        return order.view()


@app.delete("/orders/{order_id}", status_code=204)
def remove(order_id: int):
    with Session(engine) as db, db.begin():
        db.execute(delete(Order).where(Order.id == order_id))
        audit(db, order_id, "deleted")
    cache.delete(f"order:{order_id}")
    return Response(status_code=204)
