package harness

// GitRules is given to every agent that can run commands. A test suite that set up Git in a plain
// copy of a task checkout once broke every checkout of the person's repository.
const GitRules = "A plain copy of a checkout keeps its .git, which still points at the person's real repository. Never run Git, or tests that call Git, in such a copy: leave .git out of it, or git clone into a temporary directory instead. Never change Git config, except in a repository you created for a test or when the person asks for that change."
