-- v21 (compatible with v11+): Persist Instagram vetted device nonces used for logins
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
