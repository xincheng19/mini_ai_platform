CREATE TABLE tasks (
    queue_seq BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    id VARBINARY(64) NOT NULL,
    name LONGTEXT NOT NULL,
    gpu_count TINYINT UNSIGNED NOT NULL,
    status ENUM('QUEUED', 'RUNNING', 'COMPLETED', 'CANCELED') NOT NULL,
    node_id VARCHAR(32) NULL,
    created_at DATETIME(6) NOT NULL,
    started_at DATETIME(6) NULL,
    finished_at DATETIME(6) NULL,
    PRIMARY KEY (queue_seq),
    UNIQUE KEY tasks_id (id),
    KEY tasks_status (status)
) ENGINE = InnoDB DEFAULT CHARACTER SET = utf8mb4;

CREATE TABLE scheduler_lock (
    id TINYINT UNSIGNED NOT NULL,
    PRIMARY KEY (id)
) ENGINE = InnoDB;

INSERT INTO scheduler_lock (id) VALUES (1);
