-- v20 (compatible with v11+): Persist the Instagram web device cookies used for logins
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
