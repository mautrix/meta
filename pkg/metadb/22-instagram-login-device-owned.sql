-- v22 (compatible with v11+): Don't reuse Instagram app installation identities owned by a login
DELETE FROM meta_instagram_login_device
WHERE EXISTS (
    SELECT 1 FROM user_login
    WHERE user_login.bridge_id = meta_instagram_login_device.bridge_id
        AND user_login.user_mxid = meta_instagram_login_device.user_mxid
        AND user_login.metadata->'instagram_native_session'->'device'->>'device_id' = meta_instagram_login_device.device_id
);
