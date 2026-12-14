-- Encrypted dms v2: each message carries its own key, sealed to every member
--. Epochs, key requests and synced pins go. Old
-- encrypted messages stay as they are; clients show them as an old format.
-- Key pairs and passwords stay: the same keys seal v2 messages.
ALTER TABLE user_keys ADD COLUMN recovery_locked TEXT;

ALTER TABLE messages DROP COLUMN epoch_id;
DROP TABLE epoch_keys;
DROP TABLE epochs;
DROP TABLE key_requests;
ALTER TABLE users DROP COLUMN pins;
