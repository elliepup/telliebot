# Changelog

## [1.0.1](https://github.com/elliepup/telliebot/compare/v1.0.0...v1.0.1) (2026-12-14)


### Dependencies and Build

* **deps:** bump modernc.org/sqlite ([#48](https://github.com/elliepup/telliebot/issues/48)) ([a3b480b](https://github.com/elliepup/telliebot/commit/a3b480bcfe132b0a1400f0850856cdf673b7710c))

## 1.0.0 (2026-12-03)


### Features

* **bot:** add /following to see and unfollow your follows ([#27](https://github.com/elliepup/telliebot/issues/27)) ([05ed259](https://github.com/elliepup/telliebot/commit/05ed259618f74cb5309842a15e1ff8ffb5408705))
* **bot:** add /help ([#47](https://github.com/elliepup/telliebot/issues/47)) ([2cfd729](https://github.com/elliepup/telliebot/commit/2cfd729c42d278ab48d4d5bd8c0f7d8638b8b30f))
* **bot:** add /pick command with mood-based anime picks ([eadc3f7](https://github.com/elliepup/telliebot/commit/eadc3f72bfd1ff352c6d16ce4beb38e17a491e5f))
* **bot:** add /search and search-as-you-type for /follow ([#21](https://github.com/elliepup/telliebot/issues/21)) ([d5f9ea8](https://github.com/elliepup/telliebot/commit/d5f9ea81a30fc46868e9e80ad25c0a468e1ac184))
* **bot:** add /vote with timer for picking together ([#12](https://github.com/elliepup/telliebot/issues/12)) ([a70ecd0](https://github.com/elliepup/telliebot/commit/a70ecd0520823f4abe13f76429cc4416310c6ffe))
* **bot:** add groups with shared lists and notifications ([#23](https://github.com/elliepup/telliebot/issues/23)) ([a41c1d0](https://github.com/elliepup/telliebot/commit/a41c1d0e5bd1944deb36784ddbdd8dca5e64d35c))
* **bot:** add more like this button to picks ([#14](https://github.com/elliepup/telliebot/issues/14)) ([bcf959e](https://github.com/elliepup/telliebot/commit/bcf959efcfef0a20b6c00921a6246e1692c8ee7e))
* **bot:** add new-episode notifications for followed shows and anime ([#18](https://github.com/elliepup/telliebot/issues/18)) ([c195689](https://github.com/elliepup/telliebot/commit/c19568934cdb0846ac6f343a39dad4eda17f20d9))
* **bot:** add Seen it and Save buttons and a shared watchlist ([#10](https://github.com/elliepup/telliebot/issues/10)) ([7948493](https://github.com/elliepup/telliebot/commit/7948493e8848df8b12d7c562234dd2e148d67f4f))
* **bot:** add trailer link button to picks ([#4](https://github.com/elliepup/telliebot/issues/4)) ([5be27d7](https://github.com/elliepup/telliebot/commit/5be27d751b8f14f359c490c81ea6d3bcdea0e6ef))
* **bot:** combine new-episode alerts that are due at the same time ([#36](https://github.com/elliepup/telliebot/issues/36)) ([6c728f4](https://github.com/elliepup/telliebot/commit/6c728f4f993dc2352d4ecd69fd153889c9aca2b6)), closes [#32](https://github.com/elliepup/telliebot/issues/32)
* **bot:** initial telliebot scaffold with mood-based picks ([6c0c4ad](https://github.com/elliepup/telliebot/commit/6c0c4ad06c2691c1d5656c2809671039db4ecf1d))
* **bot:** let groups have a notification channel ([#37](https://github.com/elliepup/telliebot/issues/37)) ([f7f93d1](https://github.com/elliepup/telliebot/commit/f7f93d1334dbff354ba8c575fb9d3a32114d0292)), closes [#31](https://github.com/elliepup/telliebot/issues/31)
* **bot:** let people choose DMs or channel pings for new episodes ([#28](https://github.com/elliepup/telliebot/issues/28)) ([ad35595](https://github.com/elliepup/telliebot/commit/ad3559543ce46d3d01b0aece388e040e8bf8b6e8)), closes [#25](https://github.com/elliepup/telliebot/issues/25)
* **bot:** tell servers when alerts can't be posted in their channel ([#35](https://github.com/elliepup/telliebot/issues/35)) ([e05f950](https://github.com/elliepup/telliebot/commit/e05f950e451a3cb602b113d66b14ef1bd05ab6b4)), closes [#30](https://github.com/elliepup/telliebot/issues/30)
* **bot:** use embeds for replies, with one consistent style ([#26](https://github.com/elliepup/telliebot/issues/26)) ([284aadd](https://github.com/elliepup/telliebot/commit/284aadd408ce2fca9a80f36a6cf370943e0415f2)), closes [#24](https://github.com/elliepup/telliebot/issues/24)
* **pick:** add rating, length, and era filters to /pick ([#3](https://github.com/elliepup/telliebot/issues/3)) ([f7eaac9](https://github.com/elliepup/telliebot/commit/f7eaac98685784f7a455697535d0fbdb3e10f74a))
* **storage:** back up the database every night ([#34](https://github.com/elliepup/telliebot/issues/34)) ([55c4e1c](https://github.com/elliepup/telliebot/commit/55c4e1c0f1f546891f1b478c5de70fd1480e59d1)), closes [#29](https://github.com/elliepup/telliebot/issues/29)
* **tmdb:** add movie and show picks via TMDB discover ([4d453ce](https://github.com/elliepup/telliebot/commit/4d453ce92fffe5dae225662e5293414767d9b472))


### Bug Fixes

* **bot:** check group roles as changes are saved ([#45](https://github.com/elliepup/telliebot/issues/45)) ([13f6533](https://github.com/elliepup/telliebot/commit/13f6533078f7c6d9fcefa1748ead1f16c2f2580f)), closes [#41](https://github.com/elliepup/telliebot/issues/41)
* **bot:** fix bugs found in the pre-production review ([#38](https://github.com/elliepup/telliebot/issues/38)) ([7e87e47](https://github.com/elliepup/telliebot/commit/7e87e479746c6009f4c852218a8617aa331ed35b))
* **deps:** patch gorilla/websocket advisory and move to Go 1.27.4 ([#20](https://github.com/elliepup/telliebot/issues/20)) ([7ac8b26](https://github.com/elliepup/telliebot/commit/7ac8b26f2de848c06b433d2d27b1a90aaf331c88))
* **tmdb:** skip anime and kids' shows in movie and show picks ([#13](https://github.com/elliepup/telliebot/issues/13)) ([98e49ee](https://github.com/elliepup/telliebot/commit/98e49ee631ae2481bf09c1693067ff83a39e2066))


### Security

* **deps:** upgrade to Go 1.27.3 and patch vulnerable dependencies ([#2](https://github.com/elliepup/telliebot/issues/2)) ([28c1bd8](https://github.com/elliepup/telliebot/commit/28c1bd8a9e320c4497774b0e95961dfe645cf149))
* keep Discord interaction tokens out of the logs ([#46](https://github.com/elliepup/telliebot/issues/46)) ([118a787](https://github.com/elliepup/telliebot/commit/118a7870d2a9f1a58197db70be8cc204776f587a)), closes [#42](https://github.com/elliepup/telliebot/issues/42)


### Performance

* **anilist:** cache page 1 and learn the real last page ([#16](https://github.com/elliepup/telliebot/issues/16)) ([37d641e](https://github.com/elliepup/telliebot/commit/37d641e6945f0e7698de4f401d6f03e3b34b4a84)), closes [#11](https://github.com/elliepup/telliebot/issues/11)


### Dependencies and Build

* **deps:** bump modernc.org/sqlite ([#17](https://github.com/elliepup/telliebot/issues/17)) ([f4e763b](https://github.com/elliepup/telliebot/commit/f4e763b2149d4758a2a9f93117f8fe8f7d7ad85a))
* **docker:** add multi-stage Dockerfile and compose file ([84363f2](https://github.com/elliepup/telliebot/commit/84363f2e71fea1b3df2e62c2a58f3cf8fe71991f))
