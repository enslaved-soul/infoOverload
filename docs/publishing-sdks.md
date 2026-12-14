# Publishing the SDKs

For maintainers. `@infooverload/web`, `@infooverload/react-native` and `@infooverload/node` are published to npm; `@infooverload/core` is private and bundled into the web and React Native SDKs. The Python SDK goes to PyPI.

You need an npm account that owns the `@infooverload` scope (an org with that name, or rename the scope everywhere), with 2FA enabled.

```sh
npm login
npm ci
npm version patch -w @infooverload/web -w @infooverload/react-native --no-git-tag-version   # skip for the first 0.1.0
(cd sdk-web && npm pack --dry-run)        # check the file list: dist/, README, LICENSE, package.json
npm publish -w @infooverload/web          # prepublishOnly runs typecheck, tests and build first
npm publish -w @infooverload/react-native
npm publish -w @infooverload/node
# until the SDKs have been tried in a real app, publish under a tag so `npm i` doesn't pick them up by default:
#   npm publish -w @infooverload/web --tag beta

cd sdk-python && python -m build && twine upload dist/*
```

`publishConfig.access` is already `public`. A published version can't be reused, and unpublishing is only allowed for 72 hours, so dry-run first. Afterwards, tag the commit: `git tag web-v0.1.0 && git push --tags`.
