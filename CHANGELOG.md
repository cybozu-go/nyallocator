# Change Log

All notable changes to this project will be documented in this file.
This project adheres to [Semantic Versioning](http://semver.org/).

## [Unreleased]

### Changed

- Apply priority only among NodeTemplates competing for the same spare nodes in [#28](https://github.com/cybozu-go/nyallocator/pull/28)

## [1.3.0] 2026-11-12

### Changed

- Enable Takumi Guard in [#21](https://github.com/cybozu-go/nyallocator/pull/21) and [#23](https://github.com/cybozu-go/nyallocator/pull/23)
- Update dependencies for Kubernetes 1.36 in [#24](https://github.com/cybozu-go/nyallocator/pull/24)
    - Update modules in go.mod
    - Use Golang 1.27 for building
    - Use Kubernetes 1.36 for testing
    - Update GitHub Actions and development tools (controller-gen, kubectl)
- Fix flaky tests of NodeTemplate controller in [#26](https://github.com/cybozu-go/nyallocator/pull/26)
- Manage CLI tools with aqua and add cooldown period in [#25](https://github.com/cybozu-go/nyallocator/pull/25)
    - Manage CLI tools with aqua and verify them with checksums
    - Add `make maintenance` to update the tools, adopting only versions released at least 14 days ago

## [1.2.3] 2026-04-27

### Changed

- Update dependencies for Kubernetes 1.35 in [#19](https://github.com/cybozu-go/nyallocator/pull/19)
    - Update modules in go.mod
    - Use Kubernetes 1.35 for testing

## [1.2.2] 2026-04-10

### Changed

- Pin GitHub Actions to commit hashes for supply chain security in [#17](https://github.com/cybozu-go/nyallocator/pull/17)

## [1.2.1] 2026-02-17

### Changed

- Update dependencies for Kubernetes 1.34 in [#15](https://github.com/cybozu-go/nyallocator/pull/15)
    - Update modules in go.mod
    - Use Kubernetes 1.34 for testing

## [1.2.0] 2026-01-20

### Added

    - Add metrics about NodeTemplate's annotations in [#12](https://github.com/cybozu-go/nyallocator/pull/12)

### Changed

    - Minor fix in [#13](https://github.com/cybozu-go/nyallocator/pull/13)

## [1.1.3] 2025-12-24

### Changed

- Update dependencies for Kubernetes 1.33 in [#10](https://github.com/cybozu-go/nyallocator/pull/10)
    - Update modules in go.mod
    - Use Golang 1.25 for building
    - Use Kubernetes 1.33 for testing
    - Update GitHub Actions

## [1.1.2] 2025-10-30

### Changed

- Fix condition of Reconciler triggers in [#8](https://github.com/cybozu-go/nyallocator/pull/8)

## [1.1.1] 2025-09-17

### Changed

- fix incorrect VAP and unstable test in [#6](https://github.com/cybozu-go/nyallocator/pull/6)

## [1.1.0] 2025-07-30

### Changed

- add metrics of spare nodes and status of reconciliation in [#4](https://github.com/cybozu-go/nyallocator/pull/4)

## [1.0.0] 2025-07-08

### Changed

- first release in [#1](https://github.com/cybozu-go/nyallocator/pull/1)

[Unreleased]: https://github.com/cybozu-go/nyallocator/compare/v1.3.0...HEAD
[1.3.0]: https://github.com/cybozu-go/nyallocator/compare/v1.2.3...v1.3.0
[1.2.3]: https://github.com/cybozu-go/nyallocator/compare/v1.2.2...v1.2.3
[1.2.2]: https://github.com/cybozu-go/nyallocator/compare/v1.2.1...v1.2.2
[1.2.1]: https://github.com/cybozu-go/nyallocator/compare/v1.2.0...v1.2.1
[1.2.0]: https://github.com/cybozu-go/nyallocator/compare/v1.1.3...v1.2.0
[1.1.3]: https://github.com/cybozu-go/nyallocator/compare/v1.1.2...v1.1.3
[1.1.2]: https://github.com/cybozu-go/nyallocator/compare/v1.1.1...v1.1.2
[1.1.1]: https://github.com/cybozu-go/nyallocator/compare/v1.1.0...v1.1.1
[1.1.0]: https://github.com/cybozu-go/nyallocator/compare/v1.0.0...v1.1.0
[1.0.0]: https://github.com/cybozu-go/nyallocator/compare/43fd6a4d6ae34f05fc74c0ba9165574c84f0638f...v1.0.0
