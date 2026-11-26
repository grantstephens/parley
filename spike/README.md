# spike

Throwaway experiment code. Not production, no tests.

- `send` - fire one message through Resend or Mailgun (M0).
- `recv` - capture-only webhook receiver behind a tunnel; writes to ~/parley-captures (outside Syncthing) and obeys a `mode` control file (200, 500, delay:30s) to provoke retries.
- `smtp` - raw SMTP sender straight to an MX, for forged headers, long References chains and big attachments.
