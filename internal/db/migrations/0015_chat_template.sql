-- 0015_chat_template: per-chat template & persona (mockup: Template &
-- persona sheet). system_prompt is the custom/preset prompt text used
-- only in this chat; template_name is the preset name shown in the
-- menu state and banner ("" = no template). Prepended as a system
-- message by the UI on send; the server stores it, never invents it.
ALTER TABLE chats ADD COLUMN system_prompt TEXT NOT NULL DEFAULT '';
ALTER TABLE chats ADD COLUMN template_name TEXT NOT NULL DEFAULT '';
