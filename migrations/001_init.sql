CREATE TABLE events (
    id         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name       text NOT NULL,
    starts_at  timestamptz NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE seats (
    id        bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    event_id  bigint NOT NULL REFERENCES events (id),
    row_label text NOT NULL,
    number    int NOT NULL,
    UNIQUE (event_id, row_label, number)
);

CREATE TABLE holds (
    id         uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    seat_id    bigint NOT NULL REFERENCES seats (id),
    status     text NOT NULL DEFAULT 'active'
               CHECK (status IN ('active', 'confirmed', 'cancelled', 'expired')),
    expires_at timestamptz NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE UNIQUE INDEX holds_one_live_per_seat
    ON holds (seat_id) WHERE status IN ('active', 'confirmed');

CREATE INDEX holds_active_expiry
    ON holds (expires_at) WHERE status = 'active';

CREATE TABLE tickets (
    code          text PRIMARY KEY,
    hold_id       uuid NOT NULL UNIQUE REFERENCES holds (id),
    issued_at     timestamptz NOT NULL DEFAULT now(),
    checked_in_at timestamptz
);
