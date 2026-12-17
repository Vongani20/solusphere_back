CREATE TABLE IF NOT EXISTS call_signals (
    id BIGINT AUTO_INCREMENT PRIMARY KEY,
    call_id CHAR(36) NOT NULL,
    sender_id INT NOT NULL,
    kind VARCHAR(20) NOT NULL,
    payload MEDIUMTEXT NOT NULL,
    created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
    FOREIGN KEY (call_id) REFERENCES call_sessions(id) ON DELETE CASCADE,
    INDEX idx_call_signals_call (call_id, id)
);
