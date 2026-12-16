# Security policy

Please report security problems privately, not in public issues: use GitHub's
**Report a vulnerability** button on the [Security tab](https://github.com/alohasocial/cli/security/advisories/new)
of this repository. Include the version (`aloha version`), your operating system, and how to reproduce it.

We will confirm receipt within a few working days and keep you informed until a fix is released.

Things we consider in scope include: leaking tokens or app passwords (to disk in clear text where a keyring
exists, to logs, to other hosts, to the process list), terminal escape sequences from server content reaching
the terminal, the OAuth flows (state, PKCE, loopback listener), and the handling of downloaded media.
