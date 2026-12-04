-- v20 (compatible with v11+): Store Instagram REST item IDs of messages
CREATE TABLE meta_instagram_item (
    bridge_id  TEXT NOT NULL,
    login_id   TEXT NOT NULL,
    thread_id  TEXT NOT NULL,
    message_id TEXT NOT NULL,
    item_id    TEXT NOT NULL,

    PRIMARY KEY (bridge_id, login_id, message_id),
    CONSTRAINT meta_instagram_item_user_login_fkey FOREIGN KEY (bridge_id, login_id)
        REFERENCES user_login (bridge_id, id) ON DELETE CASCADE ON UPDATE CASCADE
);
CREATE UNIQUE INDEX meta_instagram_item_item_idx ON meta_instagram_item (bridge_id, login_id, thread_id, item_id);
