-- Minimal columns and JSON from a local OpenCode 1.19.6 session.
CREATE TABLE session(id TEXT PRIMARY KEY, parent_id TEXT, directory TEXT, title TEXT, time_updated INTEGER, time_archived INTEGER);
CREATE TABLE message(id TEXT PRIMARY KEY, session_id TEXT, time_created INTEGER, data TEXT);
CREATE TABLE part(id TEXT PRIMARY KEY, message_id TEXT, time_created INTEGER, data TEXT);
INSERT INTO session VALUES ('ses_test',NULL,'/sample','Verify session storage',1797582292559,NULL),
    ('ses_child','ses_test','/sample','Subagent',1797582292559,NULL),
    ('ses_old',NULL,'/sample','Old',100,NULL),
    ('ses_archived',NULL,'/sample','Archived',1797582292559,1797582292559);
INSERT INTO message VALUES ('msg_test','ses_test',1797582292067,'{"role":"user","time":{"created":1797582292067},"agent":"build"}');
INSERT INTO part VALUES ('prt_sys','msg_test',1797582292070,'{"type":"text","synthetic":true,"text":"injected"}'),
    ('prt_test','msg_test',1797582292074,'{"type":"text","text":"Test the database"}');
