-- One-time starter inventory. Never re-enable a company an operator paused.
INSERT INTO job_companies (name, website_url, careers_url, ats_provider, external_identifier, is_active, sync_interval_minutes)
VALUES
    ('Discord', 'https://discord.com', 'https://boards.greenhouse.io/discord', 'greenhouse', 'discord', true, 360),
    ('Duolingo', 'https://www.duolingo.com', 'https://boards.greenhouse.io/duolingo', 'greenhouse', 'duolingo', true, 360),
    ('Airtable', 'https://www.airtable.com', 'https://boards.greenhouse.io/airtable', 'greenhouse', 'airtable', true, 360),
    ('Gusto', 'https://gusto.com', 'https://boards.greenhouse.io/gusto', 'greenhouse', 'gusto', true, 360),
    ('Asana', 'https://asana.com', 'https://boards.greenhouse.io/asana', 'greenhouse', 'asana', true, 360),
    ('Coinbase', 'https://www.coinbase.com', 'https://boards.greenhouse.io/coinbase', 'greenhouse', 'coinbase', true, 360),
    ('Figma', 'https://www.figma.com', 'https://boards.greenhouse.io/figma', 'greenhouse', 'figma', true, 360),
    ('Datadog', 'https://www.datadoghq.com', 'https://boards.greenhouse.io/datadog', 'greenhouse', 'datadog', true, 360),
    ('Palantir', 'https://www.palantir.com', 'https://jobs.lever.co/palantir', 'lever', 'palantir', true, 360)
ON CONFLICT (careers_url) DO NOTHING;
