-- v0 -> v21 (compatible with v11+): Latest schema
CREATE TABLE meta_thread (
    parent_key BIGINT NOT NULL,
    thread_key BIGINT NOT NULL,
    message_id TEXT   NOT NULL,

    PRIMARY KEY (thread_key),
    CONSTRAINT meta_thread_message_id_unique UNIQUE (message_id)
);

CREATE TABLE meta_reconnection_state (
    bridge_id TEXT  NOT NULL,
    login_id  TEXT  NOT NULL,
    state     jsonb NOT NULL,
    last_used BIGINT,

    PRIMARY KEY (bridge_id, login_id),
    CONSTRAINT meta_reconnection_state_user_login_fkey FOREIGN KEY (bridge_id, login_id)
        REFERENCES user_login (bridge_id, id) ON DELETE CASCADE
);

CREATE TABLE meta_instagram_seq_id (
    bridge_id TEXT   NOT NULL,
    login_id  TEXT   NOT NULL,
    seq_id    BIGINT NOT NULL,
    timestamp BIGINT NOT NULL,

    PRIMARY KEY (bridge_id, login_id),
    CONSTRAINT meta_reconnection_state_user_login_fkey FOREIGN KEY (bridge_id, login_id)
        REFERENCES user_login (bridge_id, id) ON DELETE CASCADE
);

-- Short IG user ID <-> FB user ID
CREATE TABLE meta_instagram_user_id (
    igid TEXT PRIMARY KEY,
    fbid BIGINT NOT NULL UNIQUE
);

-- Long IG thread ID <-> FB thread key
CREATE TABLE meta_instagram_thread_id (
    bridge_id TEXT   NOT NULL,
    igid      TEXT   NOT NULL,
    fbid      BIGINT NOT NULL,
    login     TEXT   NOT NULL,

    PRIMARY KEY (igid, login),
    CONSTRAINT meta_ig_thread_fbid_unique UNIQUE (fbid, login),
    CONSTRAINT meta_ig_thread_user_login_fkey FOREIGN KEY (bridge_id, login)
        REFERENCES user_login (bridge_id, id) ON DELETE CASCADE ON UPDATE CASCADE
);

-- Short IG chat ID <-> FB thread key.
-- For groups, these two are usually the same value.
-- For DMs, the fbid is the recipient user ID, but the igid is a different short ID.
CREATE TABLE meta_instagram_chat_id (
    bridge_id TEXT   NOT NULL,
    igid      TEXT   NOT NULL,
    fbid      BIGINT NOT NULL,
    login     TEXT   NOT NULL,

    PRIMARY KEY (igid, login),
    CONSTRAINT meta_ig_chat_fbid_unique UNIQUE (fbid, login),
    CONSTRAINT meta_ig_chat_user_login_fkey FOREIGN KEY (bridge_id, login)
        REFERENCES user_login (bridge_id, id) ON DELETE CASCADE ON UPDATE CASCADE
);

CREATE TABLE meta_instagram_reaction (
    bridge_id           TEXT   NOT NULL,
    portal_id           TEXT   NOT NULL,
    portal_receiver     TEXT   NOT NULL,
    target_message_id   TEXT   NOT NULL,
    reaction_sender     BIGINT NOT NULL,
    reaction_message_id TEXT   NOT NULL,

    PRIMARY KEY (bridge_id, portal_receiver, reaction_message_id),
    CONSTRAINT ig_reaction_portal_fkey FOREIGN KEY (bridge_id, portal_id, portal_receiver)
        REFERENCES portal (bridge_id, id, receiver) ON DELETE CASCADE ON UPDATE CASCADE
);

CREATE TABLE meta_hybrid_thread (
    bridge_id     TEXT   NOT NULL,
    login_id      TEXT   NOT NULL,
    fb_thread_key BIGINT NOT NULL,
    thread_jid    BIGINT NOT NULL,
    thread_type   BIGINT NOT NULL,
    message_request BOOLEAN NOT NULL DEFAULT false,

    PRIMARY KEY (bridge_id, login_id, fb_thread_key),
    CONSTRAINT meta_hybrid_thread_user_login_fkey FOREIGN KEY (bridge_id, login_id)
        REFERENCES user_login (bridge_id, id) ON DELETE CASCADE ON UPDATE CASCADE
);

CREATE TABLE meta_instagram_login_device (
	bridge_id         TEXT NOT NULL,
	user_mxid         TEXT NOT NULL,
	phone_id          TEXT NOT NULL,
	device_id         TEXT NOT NULL,
	advertising_id    TEXT NOT NULL,
	android_device_id TEXT NOT NULL,
	machine_id        TEXT NOT NULL,
	usdid             TEXT NOT NULL DEFAULT '',
	usdid_key_id      TEXT NOT NULL DEFAULT '',
	usdid_private_key TEXT NOT NULL DEFAULT '',
	usdid_registered  BOOLEAN NOT NULL DEFAULT false,

	PRIMARY KEY (bridge_id, user_mxid),
	CONSTRAINT meta_instagram_login_device_user_fkey FOREIGN KEY (bridge_id, user_mxid)
		REFERENCES "user" (bridge_id, mxid) ON DELETE CASCADE ON UPDATE CASCADE
);

CREATE TABLE meta_thread_cutover (
    bridge_id                 TEXT    NOT NULL,
    login_id                  TEXT    NOT NULL,
    thread_jid                BIGINT  NOT NULL,
    open_thread_key           BIGINT  NOT NULL,
    show_open_message_history BOOLEAN NOT NULL,

    PRIMARY KEY (bridge_id, login_id, thread_jid),
    CONSTRAINT meta_thread_cutover_user_login_fkey FOREIGN KEY (bridge_id, login_id)
        REFERENCES user_login (bridge_id, id) ON DELETE CASCADE ON UPDATE CASCADE
);

CREATE TABLE meta_instagram_web_push (
    bridge_id     TEXT    NOT NULL,
    login_id      TEXT    NOT NULL,
    last_received BIGINT  NOT NULL,
    stale         BOOLEAN NOT NULL,

    PRIMARY KEY (bridge_id, login_id),
    CONSTRAINT meta_instagram_web_push_user_login_fkey FOREIGN KEY (bridge_id, login_id)
        REFERENCES user_login (bridge_id, id) ON DELETE CASCADE ON UPDATE CASCADE
);

CREATE TABLE meta_poll (
    bridge_id       TEXT   NOT NULL,
    portal_id       TEXT   NOT NULL,
    poll_id         BIGINT NOT NULL,
    portal_receiver TEXT   NOT NULL,
    message_rowid   BIGINT NOT NULL,

    PRIMARY KEY (bridge_id, portal_id, poll_id, portal_receiver),
    CONSTRAINT meta_poll_portal_fkey FOREIGN KEY (bridge_id, portal_id, portal_receiver)
        REFERENCES portal (bridge_id, id, receiver) ON DELETE CASCADE ON UPDATE CASCADE,
    CONSTRAINT meta_poll_message_fkey FOREIGN KEY (message_rowid)
        REFERENCES message (rowid) ON DELETE CASCADE ON UPDATE CASCADE
);
CREATE INDEX meta_poll_message_idx ON meta_poll (message_rowid);

CREATE TABLE meta_messenger_login_device (
    bridge_id        TEXT NOT NULL,
    user_mxid        TEXT NOT NULL,
    app_id           TEXT NOT NULL,
    device_id        TEXT NOT NULL,
    family_device_id TEXT NOT NULL,
    machine_id       TEXT NOT NULL,
    attestation_key  TEXT NOT NULL,
    usdid            TEXT NOT NULL,

    PRIMARY KEY (bridge_id, user_mxid, app_id),
    CONSTRAINT meta_messenger_login_device_user_fkey FOREIGN KEY (bridge_id, user_mxid)
        REFERENCES "user" (bridge_id, mxid) ON DELETE CASCADE ON UPDATE CASCADE
);

CREATE TABLE meta_instagram_web_device (
    bridge_id  TEXT NOT NULL,
    user_mxid  TEXT NOT NULL,
    machine_id TEXT NOT NULL,
    device_id  TEXT NOT NULL,
    datr       TEXT NOT NULL,

    PRIMARY KEY (bridge_id, user_mxid),
    CONSTRAINT meta_instagram_web_device_user_fkey FOREIGN KEY (bridge_id, user_mxid)
        REFERENCES "user" (bridge_id, mxid) ON DELETE CASCADE ON UPDATE CASCADE
);

CREATE TABLE meta_instagram_vetted_device_nonce (
    bridge_id           TEXT   NOT NULL,
    user_mxid           TEXT   NOT NULL,
    ig_user_id          TEXT   NOT NULL,
    first_factor_nonce  TEXT   NOT NULL,
    second_factor_nonce TEXT   NOT NULL,
    timestamp           BIGINT NOT NULL,

    PRIMARY KEY (bridge_id, user_mxid, ig_user_id),
    CONSTRAINT meta_instagram_vetted_device_nonce_user_fkey FOREIGN KEY (bridge_id, user_mxid)
        REFERENCES "user" (bridge_id, mxid) ON DELETE CASCADE ON UPDATE CASCADE
);
