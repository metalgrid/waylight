# Release plan: v0.3.0

> Status: LOCKED
> Approved: 2026-11-04

## Goal
Publish v0.3.0 from master with the existing display, login, and face authentication changes.
Preserve commit history. Do not install packages or change live authentication settings.

## Steps
1. Run the isolated checks and review release blockers.
2. Update Cargo and package versions. Package the display documentation and example.
3. Record release notes and commit the changes in focused groups.
4. Fast-forward master, create v0.3.0, and push master and the tag.
5. Verify the remote references.
