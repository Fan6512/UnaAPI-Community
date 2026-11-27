-- NewAPI 与 Una Business API 共用隔离 MySQL 实例，但保持独立数据库权威边界。
CREATE DATABASE IF NOT EXISTS new_api CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_ai_ci;
GRANT ALL PRIVILEGES ON new_api.* TO 'una'@'%';
