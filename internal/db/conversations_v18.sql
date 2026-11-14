-- The old local root is now mounted at /mnt/space. Device URIs are unchanged.
UPDATE conversations AS c
SET cwd = CASE
  WHEN c.cwd='local:///' THEN 'local:///mnt/space'
  WHEN EXISTS (SELECT 1 FROM sidebar_groups g WHERE g.id=c.group_id AND g.account_id=c.account_id AND g.workspace_access=0)
    THEN CASE
      WHEN c.cwd='local:///.agents/projects/' || c.group_id THEN 'local:///mnt/space'
      WHEN substr(c.cwd,1,length('local:///.agents/projects/' || c.group_id || '/'))='local:///.agents/projects/' || c.group_id || '/'
        THEN 'local:///mnt/space' || substr(c.cwd,length('local:///.agents/projects/' || c.group_id)+1)
      ELSE 'local:///mnt/space' || substr(c.cwd,length('local://')+1)
    END
  WHEN c.cwd='local:///.agents/skills' OR substr(c.cwd,1,length('local:///.agents/skills/'))='local:///.agents/skills/'
    THEN 'local:///mnt/skills' || substr(c.cwd,length('local:///.agents/skills')+1)
  WHEN c.cwd='local:///.agents/stickers' OR substr(c.cwd,1,length('local:///.agents/stickers/'))='local:///.agents/stickers/'
    THEN 'local:///mnt/stickers' || substr(c.cwd,length('local:///.agents/stickers')+1)
  ELSE 'local:///mnt/space' || substr(c.cwd,length('local://')+1)
END
WHERE substr(c.cwd,1,length('local:///'))='local:///';
