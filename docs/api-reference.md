# seadex-scout 1.0

Version\: `1.0`

- [Overview](#overview)
- [Shared concepts](#shared-concepts)
  - [The error envelope](#the-error-envelope)
  - [The wire version](#the-wire-version)
  - [Request ids](#request-ids)
  - [Accounts](#accounts)
  - [Request bodies](#request-bodies)
  - [Pages](#pages)
  - [Searching, sorting and counting a list](#searching-sorting-and-counting-a-list)
  - [Tags and If-Match](#tags-and-if-match)
  - [Sending a write again](#sending-a-write-again)
  - [Streams and live lists](#streams-and-live-lists)
  - [Caching, waits and HTTP versions](#caching-waits-and-http-versions)
  - [How the TypeScript client reads an answer](#how-the-typescript-client-reads-an-answer)
- [Area `activity`](#area-activity)
  - [`GET /api/activity` activity.list](#get-apiactivity-activitylist) - The activity log
- [Area `arr_tags`](#area-arr_tags)
  - [`GET /api/arr-tags/all` arr\_tags.all](#get-apiarr-tagsall-arr_tagsall) - The arrs' tags
- [Area `auth`](#area-auth)
  - [`GET /api/auth/activity` auth.activity](#get-apiauthactivity-authactivity) - Answers a page of what happened on the account, and the tries to sign in that failed
  - [`GET /api/auth/apikeys` auth.apikeys](#get-apiauthapikeys-authapikeys) - Lists the account's API keys, which a person needs no permission for and an API key needs api\_keys for
  - [`POST /api/auth/apikeys` auth.apikeys.create](#post-apiauthapikeys-authapikeyscreate) - Creates an API key and answers its secret once
  - [`DELETE /api/auth/apikeys/{id}` auth.apikeys.delete](#delete-apiauthapikeysid-authapikeysdelete) - Revokes one of the account's API keys, which a person needs no permission for and an API key needs api\_keys for
  - [`POST /api/auth/apikeys/{id}/pause` auth.apikeys.pause](#post-apiauthapikeysidpause-authapikeyspause) - Switches one of the account's API keys off, with every key below it, until it is resumed
  - [`POST /api/auth/apikeys/{id}/rename` auth.apikeys.rename](#post-apiauthapikeysidrename-authapikeysrename) - Renames one of the account's API keys, which a person needs no permission for and an API key needs api\_keys for
  - [`POST /api/auth/apikeys/{id}/resume` auth.apikeys.resume](#post-apiauthapikeysidresume-authapikeysresume) - Switches a paused API key on again, with the keys below it that were off for its sake
  - [`POST /api/auth/apikeys/{id}/rights` auth.apikeys.rights](#post-apiauthapikeysidrights-authapikeysrights) - Changes what one of the account's API keys may do, without a new secret
  - [`POST /api/auth/apikeys/{id}/rotate` auth.apikeys.rotate](#post-apiauthapikeysidrotate-authapikeysrotate) - Replaces an API key's secret and answers the new one once
  - [`GET /api/auth/apikeys/self` auth.apikeys.self](#get-apiauthapikeysself-authapikeysself) - Answers the API key the request came with\: what it may do and when it ends
  - [`GET /api/auth/browsers` auth.browsers](#get-apiauthbrowsers-authbrowsers) - Lists the browsers the account knows, since the person has signed in on them
  - [`DELETE /api/auth/browsers/{id}` auth.browsers.delete](#delete-apiauthbrowsersid-authbrowsersdelete) - Forgets one of the account's browsers and ends its sessions
  - [`POST /api/auth/browsers/forget-others` auth.browsers.forget\_others](#post-apiauthbrowsersforget-others-authbrowsersforget_others) - Ends every session of the account but the current one, and forgets every browser but its own
  - [`POST /api/auth/login/code` auth.login.code](#post-apiauthlogincode-authlogincode) - Completes a pending sign-in with an authenticator app code or, after a temporary password, answers the step that sets a new credential
  - [`POST /api/auth/login/passkey/begin` auth.login.passkey.begin](#post-apiauthloginpasskeybegin-authloginpasskeybegin) - Starts a passkey sign-in, unless the request's Origin header names another page
  - [`POST /api/auth/login/passkey/finish` auth.login.passkey.finish](#post-apiauthloginpasskeyfinish-authloginpasskeyfinish) - Finishes a passkey sign-in and answers the session
  - [`POST /api/auth/login/password` auth.login.password](#post-apiauthloginpassword-authloginpassword) - Signs in with a password and answers a session or a pending sign-in
  - [`POST /api/auth/login/recovery-code` auth.login.recovery\_code](#post-apiauthloginrecovery-code-authloginrecovery_code) - Checks a recovery code on a pending sign-in and answers the next step\: enrolling a new second factor or, after a temporary password, setting a new credential
  - [`POST /api/auth/login/second-passkey/begin` auth.login.second\_passkey.begin](#post-apiauthloginsecond-passkeybegin-authloginsecond_passkeybegin) - Starts the passkey assertion that completes a pending sign-in, unless the request's Origin header names another page
  - [`POST /api/auth/login/second-passkey/finish` auth.login.second\_passkey.finish](#post-apiauthloginsecond-passkeyfinish-authloginsecond_passkeyfinish) - Finishes the passkey assertion that completes a pending sign-in or, after a temporary password, answers the step that sets a new credential
  - [`POST /api/auth/login/set-passkey/begin` auth.login.set\_passkey.begin](#post-apiauthloginset-passkeybegin-authloginset_passkeybegin) - Starts the passkey registration that replaces a temporary password, unless the request's Origin header names another page
  - [`POST /api/auth/login/set-passkey/finish` auth.login.set\_passkey.finish](#post-apiauthloginset-passkeyfinish-authloginset_passkeyfinish) - Finishes the passkey registration that replaces a temporary password and answers the credential set, with no session
  - [`POST /api/auth/login/set-password` auth.login.set\_password](#post-apiauthloginset-password-authloginset_password) - Sets the password chosen after a temporary password and answers the credential set, with no session, or a pending sign-in
  - [`POST /api/auth/logout` auth.logout](#post-apiauthlogout-authlogout) - Ends the presented session and clears its cookie
  - [`GET /api/auth/me` auth.me](#get-apiauthme-authme) - Answers the signed-in account, its session and its sign-in methods
  - [`GET /api/auth/passkeys` auth.passkeys](#get-apiauthpasskeys-authpasskeys) - Lists the account's passkeys
  - [`POST /api/auth/passkeys/begin` auth.passkeys.begin](#post-apiauthpasskeysbegin-authpasskeysbegin) - Starts registering a new passkey on the account, unless the request's Origin header names another page
  - [`POST /api/auth/passkeys/finish` auth.passkeys.finish](#post-apiauthpasskeysfinish-authpasskeysfinish) - Finishes registering a passkey and answers it with any new recovery code
  - [`POST /api/auth/passkeys/{id}/remove` auth.passkeys.remove](#post-apiauthpasskeysidremove-authpasskeysremove) - Removes one of the account's passkeys
  - [`POST /api/auth/passkeys/{id}/rename` auth.passkeys.rename](#post-apiauthpasskeysidrename-authpasskeysrename) - Renames one of the account's passkeys
  - [`POST /api/auth/password/remove` auth.password.remove](#post-apiauthpasswordremove-authpasswordremove) - Removes the account's password
  - [`POST /api/auth/password/set` auth.password.set](#post-apiauthpasswordset-authpasswordset) - Sets or changes the account's password and answers any new recovery code
  - [`POST /api/auth/pending/passkey/begin` auth.pending.passkey.begin](#post-apiauthpendingpasskeybegin-authpendingpasskeybegin) - Starts the passkey registration a pending sign-in enrols, unless the request's Origin header names another page
  - [`POST /api/auth/pending/passkey/finish` auth.pending.passkey.finish](#post-apiauthpendingpasskeyfinish-authpendingpasskeyfinish) - Finishes a pending sign-in's passkey registration and signs in, or answers a temporary password's replacement set, with no session
  - [`POST /api/auth/pending/totp/begin` auth.pending.totp.begin](#post-apiauthpendingtotpbegin-authpendingtotpbegin) - Draws an authenticator app secret for a pending sign-in to enrol
  - [`POST /api/auth/pending/totp/finish` auth.pending.totp.finish](#post-apiauthpendingtotpfinish-authpendingtotpfinish) - Enrols a pending sign-in's authenticator app with its first code and signs in, or answers a temporary password's replacement set, with no session
  - [`POST /api/auth/profile/set-display-name` auth.profile.set\_display\_name](#post-apiauthprofileset-display-name-authprofileset_display_name) - Updates the signed-in account's profile
  - [`POST /api/auth/recovery-code` auth.recovery\_code](#post-apiauthrecovery-code-authrecovery_code) - Replaces the account's recovery code after a second-factor proof
  - [`GET /api/auth/rights` auth.rights](#get-apiauthrights-authrights) - Lists what people and API keys may do in this app, as a form shows it
  - [`GET /api/auth/security-log` auth.security\_log](#get-apiauthsecurity-log-authsecurity_log) - Answers a page of the security log
  - [`POST /api/auth/session/present` auth.session.present](#post-apiauthsessionpresent-authsessionpresent) - Reports that a page of the current session is open in front of its person, which counts as a use of it
  - [`POST /api/auth/session/renew` auth.session.renew](#post-apiauthsessionrenew-authsessionrenew) - Gives the current session another cookie once its own is an hour old, when the page of somebody using it asks
  - [`GET /api/auth/sessions` auth.sessions](#get-apiauthsessions-authsessions) - Lists the account's sessions
  - [`DELETE /api/auth/sessions/{id}` auth.sessions.delete](#delete-apiauthsessionsid-authsessionsdelete) - Ends one of the account's sessions
  - [`POST /api/auth/sessions/{id}/rename` auth.sessions.rename](#post-apiauthsessionsidrename-authsessionsrename) - Renames one of the account's sessions
  - [`POST /api/auth/sessions/revoke-others` auth.sessions.revoke\_others](#post-apiauthsessionsrevoke-others-authsessionsrevoke_others) - Ends every session of the account but the current one
  - [`POST /api/auth/setup/password` auth.setup.password](#post-apiauthsetuppassword-authsetuppassword) - Creates the first account with a password and answers a session or a pending sign-in
  - [`GET /api/auth/state` auth.state](#get-apiauthstate-authstate) - Answers what the sign-in screen offers\: setup, the sign-in methods and what needs HTTPS
  - [`POST /api/auth/stepup/code` auth.stepup.code](#post-apiauthstepupcode-authstepupcode) - Steps up the current session with an authenticator app code
  - [`POST /api/auth/stepup/passkey/begin` auth.stepup.passkey.begin](#post-apiauthstepuppasskeybegin-authstepuppasskeybegin) - Starts the passkey assertion that steps up the current session, unless the request's Origin header names another page
  - [`POST /api/auth/stepup/passkey/finish` auth.stepup.passkey.finish](#post-apiauthstepuppasskeyfinish-authstepuppasskeyfinish) - Finishes the passkey assertion that steps up the current session
  - [`POST /api/auth/stepup/password` auth.stepup.password](#post-apiauthstepuppassword-authstepuppassword) - Steps up the current session with the account's password, and a code of the authenticator app beside it for whoever has one
  - [`POST /api/auth/totp/begin` auth.totp.begin](#post-apiauthtotpbegin-authtotpbegin) - Draws a new authenticator app secret for the account to enrol
  - [`POST /api/auth/totp/finish` auth.totp.finish](#post-apiauthtotpfinish-authtotpfinish) - Enrols or replaces the account's authenticator app and answers any new recovery code
  - [`POST /api/auth/totp/remove` auth.totp.remove](#post-apiauthtotpremove-authtotpremove) - Removes the account's authenticator app
  - [`GET /api/auth/webauthn/signals` auth.webauthn.signals](#get-apiauthwebauthnsignals-authwebauthnsignals) - Answers the passkeys and user details the browser's WebAuthn signal calls report
  - [`GET /.well-known/change-password` auth.well\_known.change\_password](#get-well-knownchange-password-authwell_knownchange_password) - Redirects a password manager to the app's change-password page
  - [`GET /.well-known/passkey-endpoints` auth.well\_known.passkey\_endpoints](#get-well-knownpasskey-endpoints-authwell_knownpasskey_endpoints) - Answers a credential manager the app's passkey pages and the algorithms a registration offers while passkeys work
- [Area `backups`](#area-backups)
  - [`GET /api/backups/attempts/{attempt}` backups.attempts.get](#get-apibackupsattemptsattempt-backupsattemptsget) - Read how an attempt went
  - [`POST /api/backups/back` backups.back](#post-apibackupsback-backupsback) - Go back to an earlier state
  - [`GET /api/backups/folders` backups.folders](#get-apibackupsfolders-backupsfolders) - Read the folders to choose from
  - [`POST /api/backups/make` backups.make](#post-apibackupsmake-backupsmake) - Make a backup now
  - [`POST /api/backups/move` backups.move](#post-apibackupsmove-backupsmove) - Choose the folder for the backups
  - [`GET /api/backups/replaced` backups.replaced](#get-apibackupsreplaced-backupsreplaced) - Read the earlier states of the app
  - [`POST /api/backups/restore` backups.restore](#post-apibackupsrestore-backupsrestore) - Bring a backup back
  - [`GET /api/backups/runs` backups.runs](#get-apibackupsruns-backupsruns) - Read which backups there are
  - [`DELETE /api/backups/runs/{run}` backups.runs.delete](#delete-apibackupsrunsrun-backupsrunsdelete) - Delete a backup
  - [`POST /api/backups/settings` backups.settings](#post-apibackupssettings-backupssettings) - Bring back the settings of a backup alone
  - [`GET /api/backups/setup/folders` backups.setup.folders](#get-apibackupssetupfolders-backupssetupfolders) - Read the folders to choose from during the setup
  - [`POST /api/backups/setup/move` backups.setup.move](#post-apibackupssetupmove-backupssetupmove) - Choose the folder for the backups during the setup
  - [`POST /api/backups/setup/restore` backups.setup.restore](#post-apibackupssetuprestore-backupssetuprestore) - Bring a backup back during the setup
  - [`GET /api/backups/setup/runs` backups.setup.runs](#get-apibackupssetupruns-backupssetupruns) - Read which backups there are during the setup
  - [`GET /api/backups/setup/state` backups.setup.state](#get-apibackupssetupstate-backupssetupstate) - Read how the backups stand during the setup
  - [`GET /api/backups/state` backups.state](#get-apibackupsstate-backupsstate) - Read how the backups stand
  - [`POST /api/backups/withdraw` backups.withdraw](#post-apibackupswithdraw-backupswithdraw) - Take back what waits for the restart
- [Area `bootstrap`](#area-bootstrap)
  - [`GET /api/bootstrap` bootstrap.get](#get-apibootstrap-bootstrapget) - What every page reads first
- [Area `copies`](#area-copies)
  - [`POST /api/copies/{al_id}/{arr}/dismiss` copies.dismiss](#post-apicopiesal_idarrdismiss-copiesdismiss) - Dismiss a copy's finding until SeaDex changes
  - [`POST /api/copies/dismiss-many` copies.dismiss\_many](#post-apicopiesdismiss-many-copiesdismiss_many) - Dismiss many copies
  - [`POST /api/copies/{al_id}/{arr}/restore` copies.restore](#post-apicopiesal_idarrrestore-copiesrestore) - Show a dismissed copy again
  - [`POST /api/copies/restore-many` copies.restore\_many](#post-apicopiesrestore-many-copiesrestore_many) - Show many copies again
- [Area `document`](#area-document)
  - [`GET /.well-known/api-catalog` document.api\_catalog](#get-well-knownapi-catalog-documentapi_catalog) - Read the API catalog
  - [`GET /api/openapi.json` document.get](#get-apiopenapijson-documentget) - Read the API document
  - [`GET /api/reference` document.reference](#get-apireference-documentreference) - Read the API reference
  - [`GET /api/version` document.version](#get-apiversion-documentversion) - Read the API version
- [Area `entries`](#area-entries)
  - [`GET /api/entries/{al_id}` entries.get](#get-apientriesal_id-entriesget) - One AniList entry
  - [`GET /api/entries/{al_id}/grabs` entries.grabs](#get-apientriesal_idgrabs-entriesgrabs) - Every grab of one entry
  - [`POST /api/entries/{al_id}/ignore` entries.ignore](#post-apientriesal_idignore-entriesignore) - Ignore an entry
  - [`POST /api/entries/{al_id}/recheck` entries.recheck](#post-apientriesal_idrecheck-entriesrecheck) - Re-check one entry
  - [`POST /api/entries/{al_id}/unignore` entries.unignore](#post-apientriesal_idunignore-entriesunignore) - Unignore an entry
  - [`POST /api/entries/{al_id}/verify` entries.verify](#post-apientriesal_idverify-entriesverify) - Check an entry's copies against their arrs
- [Area `feed`](#area-feed)
  - [`GET /api/feed` feed.get](#get-apifeed-feedget) - The feed snapshot
- [Area `feed_keys`](#area-feed_keys)
  - [`GET /api/feed/keys/all` feed\_keys.all](#get-apifeedkeysall-feed_keysall) - The feed keys
  - [`POST /api/feed/keys` feed\_keys.create](#post-apifeedkeys-feed_keyscreate) - Create a feed key
  - [`DELETE /api/feed/keys/{id}` feed\_keys.delete](#delete-apifeedkeysid-feed_keysdelete) - Revoke a feed key
  - [`POST /api/feed/keys/{id}/rename` feed\_keys.rename](#post-apifeedkeysidrename-feed_keysrename) - Rename a feed key
- [Area `findings`](#area-findings)
  - [`GET /api/findings/{finding}` findings.get](#get-apifindingsfinding-findingsget) - One finding an alert told of
- [Area `last_seen`](#area-last_seen)
  - [`POST /api/me/last-seen/mark` last\_seen.mark](#post-apimelast-seenmark-last_seenmark) - Mark everything seen up to a cursor
  - [`POST /api/me/last-seen/undo` last\_seen.undo](#post-apimelast-seenundo-last_seenundo) - Undo a Mark all seen
- [Area `library`](#area-library)
  - [`GET /api/library/counts` library.counts](#get-apilibrarycounts-librarycounts) - The Library's counts
  - [`GET /api/library/export` library.export](#get-apilibraryexport-libraryexport) - Export the Library's query as one file
  - [`GET /api/library` library.list](#get-apilibrary-librarylist) - The library
- [Area `lists`](#area-lists)
  - [`GET /api/lists/live` lists.live](#get-apilistslive-listslive) - Hear when a list changes
  - [`GET /api/lists/now` lists.now](#get-apilistsnow-listsnow) - Ask at which version lists are
- [Area `overrides`](#area-overrides)
  - [`GET /api/overrides/all` overrides.all](#get-apioverridesall-overridesall) - The mapping overrides
  - [`DELETE /api/overrides/{al_id}` overrides.delete](#delete-apioverridesal_id-overridesdelete) - Remove an override
  - [`GET /api/overrides/export` overrides.export](#get-apioverridesexport-overridesexport) - Export the overrides as overrides.json
  - [`POST /api/overrides/import` overrides.import](#post-apioverridesimport-overridesimport) - Import an overrides.json file
  - [`POST /api/overrides/{al_id}/preview` overrides.preview](#post-apioverridesal_idpreview-overridespreview) - Preview an override
  - [`PUT /api/overrides/{al_id}` overrides.save](#put-apioverridesal_id-overridessave) - Save an override
- [Area `passes`](#area-passes)
  - [`POST /api/passes/{id}/cancel` passes.cancel](#post-apipassesidcancel-passescancel) - Cancel a pass
  - [`POST /api/passes` passes.start](#post-apipasses-passesstart) - Start a pass
- [Area `releases`](#area-releases)
  - [`GET /api/releases` releases.list](#get-apireleases-releaseslist) - The releases the feed served
- [Area `settings`](#area-settings)
  - [`GET /api/settings/backups` settings.backups.get](#get-apisettingsbackups-settingsbackupsget) - Read the settings Backups
  - [`PUT /api/settings/backups` settings.backups.save](#put-apisettingsbackups-settingsbackupssave) - Save the settings Backups
  - [`POST /api/settings/backups/check` settings.backups.save.check](#post-apisettingsbackupscheck-settingsbackupssavecheck) - Check settings.backups.save
  - [`GET /api/settings/changes` settings.changes](#get-apisettingschanges-settingschanges) - Page through the history of the settings
  - [`GET /api/settings/checks` settings.checks.get](#get-apisettingschecks-settingschecksget) - Read the settings Checks
  - [`PUT /api/settings/checks` settings.checks.save](#put-apisettingschecks-settingscheckssave) - Save the settings Checks
  - [`POST /api/settings/checks/check` settings.checks.save.check](#post-apisettingscheckscheck-settingscheckssavecheck) - Check settings.checks.save
  - [`POST /api/settings/confirm` settings.confirm](#post-apisettingsconfirm-settingsconfirm) - Say that the settings are right
  - [`GET /api/settings/display` settings.display.get](#get-apisettingsdisplay-settingsdisplayget) - Read the settings Display
  - [`PUT /api/settings/display` settings.display.save](#put-apisettingsdisplay-settingsdisplaysave) - Save the settings Display
  - [`POST /api/settings/display/check` settings.display.save.check](#post-apisettingsdisplaycheck-settingsdisplaysavecheck) - Check settings.display.save
  - [`GET /api/settings/export` settings.export](#get-apisettingsexport-settingsexport) - Take the settings away as a file
  - [`GET /api/settings/filters` settings.filters.get](#get-apisettingsfilters-settingsfiltersget) - Read the settings Filters
  - [`PUT /api/settings/filters` settings.filters.save](#put-apisettingsfilters-settingsfilterssave) - Save the settings Filters
  - [`POST /api/settings/filters/check` settings.filters.save.check](#post-apisettingsfilterscheck-settingsfilterssavecheck) - Check settings.filters.save
  - [`GET /api/settings/general` settings.general.get](#get-apisettingsgeneral-settingsgeneralget) - Read the settings General
  - [`PUT /api/settings/general` settings.general.save](#put-apisettingsgeneral-settingsgeneralsave) - Save the settings General
  - [`POST /api/settings/general/check` settings.general.save.check](#post-apisettingsgeneralcheck-settingsgeneralsavecheck) - Check settings.general.save
  - [`POST /api/settings/import` settings.import](#post-apisettingsimport-settingsimport) - Bring a file of settings in
  - [`POST /api/settings/import/check` settings.import.check](#post-apisettingsimportcheck-settingsimportcheck) - Say what a file of settings would change
  - [`GET /api/settings/indexer` settings.indexer.get](#get-apisettingsindexer-settingsindexerget) - Read the settings Indexer
  - [`PUT /api/settings/indexer` settings.indexer.save](#put-apisettingsindexer-settingsindexersave) - Save the settings Indexer
  - [`POST /api/settings/indexer/check` settings.indexer.save.check](#post-apisettingsindexercheck-settingsindexersavecheck) - Check settings.indexer.save
  - [`POST /api/settings/indexer/test` settings.indexer.test](#post-apisettingsindexertest-settingsindexertest) - Test the connection to Prowlarr
  - [`GET /api/settings/log` settings.log.get](#get-apisettingslog-settingslogget) - Read the settings Log
  - [`PUT /api/settings/log` settings.log.save](#put-apisettingslog-settingslogsave) - Save the settings Log
  - [`POST /api/settings/log/check` settings.log.save.check](#post-apisettingslogcheck-settingslogsavecheck) - Check settings.log.save
  - [`GET /api/settings/radarr` settings.radarr.get](#get-apisettingsradarr-settingsradarrget) - Read the settings Radarr
  - [`PUT /api/settings/radarr` settings.radarr.save](#put-apisettingsradarr-settingsradarrsave) - Save the settings Radarr
  - [`POST /api/settings/radarr/check` settings.radarr.save.check](#post-apisettingsradarrcheck-settingsradarrsavecheck) - Check settings.radarr.save
  - [`POST /api/settings/radarr/test` settings.radarr.test](#post-apisettingsradarrtest-settingsradarrtest) - Test the connection to Radarr
  - [`GET /api/settings/sections` settings.sections](#get-apisettingssections-settingssections) - List the sections of the settings
  - [`GET /api/settings/sonarr` settings.sonarr.get](#get-apisettingssonarr-settingssonarrget) - Read the settings Sonarr
  - [`PUT /api/settings/sonarr` settings.sonarr.save](#put-apisettingssonarr-settingssonarrsave) - Save the settings Sonarr
  - [`POST /api/settings/sonarr/check` settings.sonarr.save.check](#post-apisettingssonarrcheck-settingssonarrsavecheck) - Check settings.sonarr.save
  - [`POST /api/settings/sonarr/test` settings.sonarr.test](#post-apisettingssonarrtest-settingssonarrtest) - Test the connection to Sonarr
- [Area `signin`](#area-signin)
  - [`GET /api/signin/address` signin.address.get](#get-apisigninaddress-signinaddressget) - Read the settings Address
  - [`PUT /api/signin/address` signin.address.save](#put-apisigninaddress-signinaddresssave) - Save the settings Address
  - [`POST /api/signin/address/check` signin.address.save.check](#post-apisigninaddresscheck-signinaddresssavecheck) - Check signin.address.save
  - [`GET /api/signin/changes` signin.changes](#get-apisigninchanges-signinchanges) - Page through the history of the settings
  - [`GET /api/signin/export` signin.export](#get-apisigninexport-signinexport) - Take the settings away as a file
  - [`GET /api/signin/factors` signin.factors.get](#get-apisigninfactors-signinfactorsget) - Read the settings How people sign in
  - [`PUT /api/signin/factors` signin.factors.save](#put-apisigninfactors-signinfactorssave) - Save the settings How people sign in
  - [`POST /api/signin/factors/check` signin.factors.save.check](#post-apisigninfactorscheck-signinfactorssavecheck) - Check signin.factors.save
  - [`POST /api/signin/import` signin.import](#post-apisigninimport-signinimport) - Bring a file of settings in
  - [`GET /api/signin/sections` signin.sections](#get-apisigninsections-signinsections) - List the sections of the settings
  - [`GET /api/signin/stay` signin.stay.get](#get-apisigninstay-signinstayget) - Read the settings How long somebody stays signed in
  - [`PUT /api/signin/stay` signin.stay.save](#put-apisigninstay-signinstaysave) - Save the settings How long somebody stays signed in
  - [`POST /api/signin/stay/check` signin.stay.save.check](#post-apisigninstaycheck-signinstaysavecheck) - Check signin.stay.save
- [Area `status`](#area-status)
  - [`GET /api/status/codes/all` status.codes.all](#get-apistatuscodesall-statuscodesall) - What can be wrong
  - [`GET /api/status/components/{component}` status.component.get](#get-apistatuscomponentscomponent-statuscomponentget) - One component
  - [`GET /api/status` status.get](#get-apistatus-statusget) - What is wrong, and what runs
- [Area `store`](#area-store)
  - [`POST /api/store/verify` store.verify](#post-apistoreverify-storeverify) - Verify the store
- [Area `tags`](#area-tags)
  - [`GET /api/tags/all` tags.all](#get-apitagsall-tagsall) - SeaDex's tags
- [Errors](#errors)
- [Shapes](#shapes)
  - [Shape `AccessDetail`](#shape-accessdetail)
  - [Shape `AccountView`](#shape-accountview)
  - [Shape `Action`](#shape-action)
  - [Shape `Activity`](#shape-activity)
  - [Shape `ActivityEntryView`](#shape-activityentryview)
  - [Shape `ActivityFilter`](#shape-activityfilter)
  - [Shape `ActivityKind`](#shape-activitykind)
  - [Shape `ActivityRow`](#shape-activityrow)
  - [Shape `ActivityTotals`](#shape-activitytotals)
  - [Shape `ActivityView`](#shape-activityview)
  - [Shape `Address`](#shape-address)
  - [Shape `AddressInput`](#shape-addressinput)
  - [Shape `Arr`](#shape-arr)
  - [Shape `ArrAPI`](#shape-arrapi)
  - [Shape `ArrConnection`](#shape-arrconnection)
  - [Shape `ArrConnectionInput`](#shape-arrconnectioninput)
  - [Shape `ArrFailure`](#shape-arrfailure)
  - [Shape `ArrFailure.arr_bad_answer`](#shape-arrfailurearr_bad_answer)
  - [Shape `ArrFailure.arr_changed`](#shape-arrfailurearr_changed)
  - [Shape `ArrFailure.arr_episodes_failed`](#shape-arrfailurearr_episodes_failed)
  - [Shape `ArrFailure.arr_not_sent`](#shape-arrfailurearr_not_sent)
  - [Shape `ArrFailure.arr_status`](#shape-arrfailurearr_status)
  - [Shape `ArrFailure.arr_timeout`](#shape-arrfailurearr_timeout)
  - [Shape `ArrFailure.arr_unauthorized`](#shape-arrfailurearr_unauthorized)
  - [Shape `ArrFailure.arr_unreachable`](#shape-arrfailurearr_unreachable)
  - [Shape `ArrFailure.arr_unsupported`](#shape-arrfailurearr_unsupported)
  - [Shape `ArrFailureCode`](#shape-arrfailurecode)
  - [Shape `ArrFailureReason`](#shape-arrfailurereason)
  - [Shape `ArrItem`](#shape-arritem)
  - [Shape `ArrSecrets`](#shape-arrsecrets)
  - [Shape `ArrTag`](#shape-arrtag)
  - [Shape `ArrTags`](#shape-arrtags)
  - [Shape `ArrWalkDetail`](#shape-arrwalkdetail)
  - [Shape `Asked`](#shape-asked)
  - [Shape `Attempt`](#shape-attempt)
  - [Shape `AuthenticationResponseJSON`](#shape-authenticationresponsejson)
  - [Shape `AuthenticatorAssertionResponseJSON`](#shape-authenticatorassertionresponsejson)
  - [Shape `AuthenticatorAttestationResponseJSON`](#shape-authenticatorattestationresponsejson)
  - [Shape `Back`](#shape-back)
  - [Shape `BackupChange`](#shape-backupchange)
  - [Shape `BackupCondition`](#shape-backupcondition)
  - [Shape `BackupOutcome`](#shape-backupoutcome)
  - [Shape `BackupRun`](#shape-backuprun)
  - [Shape `BackupSettings`](#shape-backupsettings)
  - [Shape `BackupSettingsInput`](#shape-backupsettingsinput)
  - [Shape `BackupState`](#shape-backupstate)
  - [Shape `Bootstrap`](#shape-bootstrap)
  - [Shape `BrowserView`](#shape-browserview)
  - [Shape `CallCause`](#shape-callcause)
  - [Shape `CallFailure`](#shape-callfailure)
  - [Shape `CancelState`](#shape-cancelstate)
  - [Shape `CeremonyResponse`](#shape-ceremonyresponse)
  - [Shape `Change`](#shape-change)
  - [Shape `ChangedTable`](#shape-changedtable)
  - [Shape `Checked`](#shape-checked)
  - [Shape `CheckedField`](#shape-checkedfield)
  - [Shape `CheckedFile`](#shape-checkedfile)
  - [Shape `CheckedWarning`](#shape-checkedwarning)
  - [Shape `Checks`](#shape-checks)
  - [Shape `ChecksInput`](#shape-checksinput)
  - [Shape `ClosedValue`](#shape-closedvalue)
  - [Shape `Code`](#shape-code)
  - [Shape `CodeRequest`](#shape-coderequest)
  - [Shape `Column`](#shape-column)
  - [Shape `Component`](#shape-component)
  - [Shape `ComponentDetail`](#shape-componentdetail)
  - [Shape `ComponentKind`](#shape-componentkind)
  - [Shape `Condition`](#shape-condition)
  - [Shape `ConditionCode`](#shape-conditioncode)
  - [Shape `ConnectionCheck`](#shape-connectioncheck)
  - [Shape `ConnectionCheck.connected`](#shape-connectioncheckconnected)
  - [Shape `ConnectionCheck.failed`](#shape-connectioncheckfailed)
  - [Shape `ConnectionOutcome`](#shape-connectionoutcome)
  - [Shape `ConnectionReason`](#shape-connectionreason)
  - [Shape `Copy`](#shape-copy)
  - [Shape `CopyChecked`](#shape-copychecked)
  - [Shape `CopyChecked.error`](#shape-copycheckederror)
  - [Shape `CopyChecked.gone`](#shape-copycheckedgone)
  - [Shape `CopyChecked.same`](#shape-copycheckedsame)
  - [Shape `CopyChecked.updated`](#shape-copycheckedupdated)
  - [Shape `CopyDismissal`](#shape-copydismissal)
  - [Shape `CopyGrabs`](#shape-copygrabs)
  - [Shape `CopyHistory`](#shape-copyhistory)
  - [Shape `CopyJudgement`](#shape-copyjudgement)
  - [Shape `CopyPreview`](#shape-copypreview)
  - [Shape `CopyRelease`](#shape-copyrelease)
  - [Shape `CopyScope`](#shape-copyscope)
  - [Shape `CopyShape`](#shape-copyshape)
  - [Shape `CopyUpgrade`](#shape-copyupgrade)
  - [Shape `CredentialParameter`](#shape-credentialparameter)
  - [Shape `CredentialSecret`](#shape-credentialsecret)
  - [Shape `CredentialSetResponse`](#shape-credentialsetresponse)
  - [Shape `CredentialsDetail`](#shape-credentialsdetail)
  - [Shape `CurrentCondition`](#shape-currentcondition)
  - [Shape `CurrentSessionView`](#shape-currentsessionview)
  - [Shape `Dismissal`](#shape-dismissal)
  - [Shape `DismissalBulkClear`](#shape-dismissalbulkclear)
  - [Shape `DismissalBulkResult`](#shape-dismissalbulkresult)
  - [Shape `DismissalBulkSet`](#shape-dismissalbulkset)
  - [Shape `DismissalItem`](#shape-dismissalitem)
  - [Shape `DismissalOutcome`](#shape-dismissaloutcome)
  - [Shape `DismissalResult`](#shape-dismissalresult)
  - [Shape `DismissalSet`](#shape-dismissalset)
  - [Shape `Display`](#shape-display)
  - [Shape `DisplayInput`](#shape-displayinput)
  - [Shape `Effect`](#shape-effect)
  - [Shape `EnrolledResponse`](#shape-enrolledresponse)
  - [Shape `EnrolmentOutcome`](#shape-enrolmentoutcome)
  - [Shape `Entry`](#shape-entry)
  - [Shape `EntryChecked`](#shape-entrychecked)
  - [Shape `EntryGrabs`](#shape-entrygrabs)
  - [Shape `Envelope`](#shape-envelope)
  - [Shape `EnvelopeField`](#shape-envelopefield)
  - [Shape `EnvelopeRange`](#shape-enveloperange)
  - [Shape `EpisodeRef`](#shape-episoderef)
  - [Shape `ExportFormat`](#shape-exportformat)
  - [Shape `FactKind`](#shape-factkind)
  - [Shape `FactSpec`](#shape-factspec)
  - [Shape `FactorRemovalRequest`](#shape-factorremovalrequest)
  - [Shape `Factors`](#shape-factors)
  - [Shape `FactorsInput`](#shape-factorsinput)
  - [Shape `Facts`](#shape-facts)
  - [Shape `FailedTriesView`](#shape-failedtriesview)
  - [Shape `Fault`](#shape-fault)
  - [Shape `Feed`](#shape-feed)
  - [Shape `FeedKey`](#shape-feedkey)
  - [Shape `FeedKeyCreated`](#shape-feedkeycreated)
  - [Shape `FeedKeyName`](#shape-feedkeyname)
  - [Shape `FeedKeys`](#shape-feedkeys)
  - [Shape `FeedScope`](#shape-feedscope)
  - [Shape `FeedWithheld`](#shape-feedwithheld)
  - [Shape `File`](#shape-file)
  - [Shape `Filters`](#shape-filters)
  - [Shape `FiltersInput`](#shape-filtersinput)
  - [Shape `Finding`](#shape-finding)
  - [Shape `FindingLink`](#shape-findinglink)
  - [Shape `Flag`](#shape-flag)
  - [Shape `Folder`](#shape-folder)
  - [Shape `Folders`](#shape-folders)
  - [Shape `GateCode`](#shape-gatecode)
  - [Shape `GateDisable`](#shape-gatedisable)
  - [Shape `GateHealth`](#shape-gatehealth)
  - [Shape `GatePool`](#shape-gatepool)
  - [Shape `GateState`](#shape-gatestate)
  - [Shape `GeneralSettings`](#shape-generalsettings)
  - [Shape `GeneralSettingsInput`](#shape-generalsettingsinput)
  - [Shape `GrabRecord`](#shape-grabrecord)
  - [Shape `GrabSource`](#shape-grabsource)
  - [Shape `GrabState`](#shape-grabstate)
  - [Shape `HarvestLatch`](#shape-harvestlatch)
  - [Shape `HealthState`](#shape-healthstate)
  - [Shape `HiddenReason`](#shape-hiddenreason)
  - [Shape `Holds`](#shape-holds)
  - [Shape `IgnoreSaved`](#shape-ignoresaved)
  - [Shape `Imported`](#shape-imported)
  - [Shape `Indexer`](#shape-indexer)
  - [Shape `IndexerCheck`](#shape-indexercheck)
  - [Shape `IndexerInput`](#shape-indexerinput)
  - [Shape `IndexerSecrets`](#shape-indexersecrets)
  - [Shape `KeyCreatedResponse`](#shape-keycreatedresponse)
  - [Shape `KeyRightsRequest`](#shape-keyrightsrequest)
  - [Shape `KeyVerdict`](#shape-keyverdict)
  - [Shape `KeyView`](#shape-keyview)
  - [Shape `LastChange`](#shape-lastchange)
  - [Shape `LastSeen`](#shape-lastseen)
  - [Shape `LastSeenSet`](#shape-lastseenset)
  - [Shape `LastSeenUndo`](#shape-lastseenundo)
  - [Shape `Level`](#shape-level)
  - [Shape `Library`](#shape-library)
  - [Shape `LibraryCopy`](#shape-librarycopy)
  - [Shape `LibraryCounts`](#shape-librarycounts)
  - [Shape `LibraryFacets`](#shape-libraryfacets)
  - [Shape `LibraryFilter`](#shape-libraryfilter)
  - [Shape `LibrarySort`](#shape-librarysort)
  - [Shape `List_Change`](#shape-list_change)
  - [Shape `ListsWord`](#shape-listsword)
  - [Shape `Log`](#shape-log)
  - [Shape `LogActorView`](#shape-logactorview)
  - [Shape `LogClassView`](#shape-logclassview)
  - [Shape `LogEntryView`](#shape-logentryview)
  - [Shape `LogInput`](#shape-loginput)
  - [Shape `LogLevel`](#shape-loglevel)
  - [Shape `LogOrder`](#shape-logorder)
  - [Shape `LoginRequest`](#shape-loginrequest)
  - [Shape `Mapping`](#shape-mapping)
  - [Shape `MatchedBy`](#shape-matchedby)
  - [Shape `MeResponse`](#shape-meresponse)
  - [Shape `MethodsView`](#shape-methodsview)
  - [Shape `Move`](#shape-move)
  - [Shape `NameRequest`](#shape-namerequest)
  - [Shape `NeedFilter`](#shape-needfilter)
  - [Shape `NewKeyRequest`](#shape-newkeyrequest)
  - [Shape `NoSecrets`](#shape-nosecrets)
  - [Shape `Notice`](#shape-notice)
  - [Shape `NoticeKind`](#shape-noticekind)
  - [Shape `Numbering`](#shape-numbering)
  - [Shape `Only`](#shape-only)
  - [Shape `OpenCheck`](#shape-opencheck)
  - [Shape `Override`](#shape-override)
  - [Shape `OverrideBody`](#shape-overridebody)
  - [Shape `OverridePreview`](#shape-overridepreview)
  - [Shape `OverrideRow`](#shape-overriderow)
  - [Shape `OverrideSaved`](#shape-overridesaved)
  - [Shape `Overrides`](#shape-overrides)
  - [Shape `OverridesImport`](#shape-overridesimport)
  - [Shape `OverridesImported`](#shape-overridesimported)
  - [Shape `PassCancelled`](#shape-passcancelled)
  - [Shape `PassKind`](#shape-passkind)
  - [Shape `PassPhase`](#shape-passphase)
  - [Shape `PassStart`](#shape-passstart)
  - [Shape `PassStarted`](#shape-passstarted)
  - [Shape `PasskeyCapabilities`](#shape-passkeycapabilities)
  - [Shape `PasskeyEndpointsResponse`](#shape-passkeyendpointsresponse)
  - [Shape `PasskeyRegisteredResponse`](#shape-passkeyregisteredresponse)
  - [Shape `PasskeySignalAccepted`](#shape-passkeysignalaccepted)
  - [Shape `PasskeySignalUser`](#shape-passkeysignaluser)
  - [Shape `PasskeySignals`](#shape-passkeysignals)
  - [Shape `PasskeySignedInResponse`](#shape-passkeysignedinresponse)
  - [Shape `PasskeyStepOutcome`](#shape-passkeystepoutcome)
  - [Shape `PasskeyView`](#shape-passkeyview)
  - [Shape `PasswordChangeRequest`](#shape-passwordchangerequest)
  - [Shape `PasswordLengthView`](#shape-passwordlengthview)
  - [Shape `PasswordRemoveRequest`](#shape-passwordremoverequest)
  - [Shape `PasswordRequest`](#shape-passwordrequest)
  - [Shape `Past`](#shape-past)
  - [Shape `Pending`](#shape-pending)
  - [Shape `PendingTOTPBeginResponse`](#shape-pendingtotpbeginresponse)
  - [Shape `PhaseDuration`](#shape-phaseduration)
  - [Shape `PlaceCause`](#shape-placecause)
  - [Shape `ProfileRequest`](#shape-profilerequest)
  - [Shape `ProwlarrClass`](#shape-prowlarrclass)
  - [Shape `ProwlarrDetail`](#shape-prowlarrdetail)
  - [Shape `ProwlarrFailures`](#shape-prowlarrfailures)
  - [Shape `QueuedPass`](#shape-queuedpass)
  - [Shape `RangeUnit`](#shape-rangeunit)
  - [Shape `RecoveryCodeIssuedResponse`](#shape-recoverycodeissuedresponse)
  - [Shape `RecoveryCodeResponse`](#shape-recoverycoderesponse)
  - [Shape `Refused`](#shape-refused)
  - [Shape `RegistrationResponseJSON`](#shape-registrationresponsejson)
  - [Shape `ReleaseCopy`](#shape-releasecopy)
  - [Shape `ReleaseItem`](#shape-releaseitem)
  - [Shape `ReleaseNote`](#shape-releasenote)
  - [Shape `ReleaseStatus`](#shape-releasestatus)
  - [Shape `Releases`](#shape-releases)
  - [Shape `Replaced`](#shape-replaced)
  - [Shape `Replacer`](#shape-replacer)
  - [Shape `Restore`](#shape-restore)
  - [Shape `RestoreItem`](#shape-restoreitem)
  - [Shape `Right`](#shape-right)
  - [Shape `RightView`](#shape-rightview)
  - [Shape `RunOutcome`](#shape-runoutcome)
  - [Shape `RunRow`](#shape-runrow)
  - [Shape `RunningPass`](#shape-runningpass)
  - [Shape `Runs`](#shape-runs)
  - [Shape `Save_Address_NoSecrets`](#shape-save_address_nosecrets)
  - [Shape `Save_ArrConnection_ArrSecrets`](#shape-save_arrconnection_arrsecrets)
  - [Shape `Save_BackupSettings_NoSecrets`](#shape-save_backupsettings_nosecrets)
  - [Shape `Save_Checks_NoSecrets`](#shape-save_checks_nosecrets)
  - [Shape `Save_Display_NoSecrets`](#shape-save_display_nosecrets)
  - [Shape `Save_Factors_NoSecrets`](#shape-save_factors_nosecrets)
  - [Shape `Save_Filters_NoSecrets`](#shape-save_filters_nosecrets)
  - [Shape `Save_GeneralSettings_NoSecrets`](#shape-save_generalsettings_nosecrets)
  - [Shape `Save_Indexer_IndexerSecrets`](#shape-save_indexer_indexersecrets)
  - [Shape `Save_Log_NoSecrets`](#shape-save_log_nosecrets)
  - [Shape `Save_Stay_NoSecrets`](#shape-save_stay_nosecrets)
  - [Shape `Saved`](#shape-saved)
  - [Shape `Scope`](#shape-scope)
  - [Shape `SeaDexFilter`](#shape-seadexfilter)
  - [Shape `SeaDexRecord`](#shape-seadexrecord)
  - [Shape `SeaDexRelease`](#shape-seadexrelease)
  - [Shape `SecondFactorProof`](#shape-secondfactorproof)
  - [Shape `SecretState`](#shape-secretstate)
  - [Shape `SectionEffect`](#shape-sectioneffect)
  - [Shape `SectionLoss`](#shape-sectionloss)
  - [Shape `SectionState`](#shape-sectionstate)
  - [Shape `Sections`](#shape-sections)
  - [Shape `SecurityLogView`](#shape-securitylogview)
  - [Shape `SeenFilter`](#shape-seenfilter)
  - [Shape `SessionRenewedResponse`](#shape-sessionrenewedresponse)
  - [Shape `SessionView`](#shape-sessionview)
  - [Shape `SetPasswordRequest`](#shape-setpasswordrequest)
  - [Shape `SettingsOf`](#shape-settingsof)
  - [Shape `SetupPasswordRequest`](#shape-setuppasswordrequest)
  - [Shape `SignInOutcome`](#shape-signinoutcome)
  - [Shape `SignedInResponse`](#shape-signedinresponse)
  - [Shape `SinceMark`](#shape-sincemark)
  - [Shape `SkippedArr`](#shape-skippedarr)
  - [Shape `StartKind`](#shape-startkind)
  - [Shape `StateResponse`](#shape-stateresponse)
  - [Shape `Status`](#shape-status)
  - [Shape `Stay`](#shape-stay)
  - [Shape `StayInput`](#shape-stayinput)
  - [Shape `StepUpCodeRequest`](#shape-stepupcoderequest)
  - [Shape `StoreDetail`](#shape-storedetail)
  - [Shape `StoreVerify`](#shape-storeverify)
  - [Shape `Surface`](#shape-surface)
  - [Shape `TOTPBeginResponse`](#shape-totpbeginresponse)
  - [Shape `TOTPFinishRequest`](#shape-totpfinishrequest)
  - [Shape `TOTPView`](#shape-totpview)
  - [Shape `Tag`](#shape-tag)
  - [Shape `TagState`](#shape-tagstate)
  - [Shape `Tags`](#shape-tags)
  - [Shape `TicketRequest`](#shape-ticketrequest)
  - [Shape `TrackerCheck`](#shape-trackercheck)
  - [Shape `TrackerFilter`](#shape-trackerfilter)
  - [Shape `Trouble`](#shape-trouble)
  - [Shape `UnreachableCause`](#shape-unreachablecause)
  - [Shape `UnreadSeries`](#shape-unreadseries)
  - [Shape `Upstream`](#shape-upstream)
  - [Shape `Verdict`](#shape-verdict)
  - [Shape `VersionAnswer`](#shape-versionanswer)
  - [Shape `View_Address`](#shape-view_address)
  - [Shape `View_ArrConnection`](#shape-view_arrconnection)
  - [Shape `View_BackupSettings`](#shape-view_backupsettings)
  - [Shape `View_Checks`](#shape-view_checks)
  - [Shape `View_Display`](#shape-view_display)
  - [Shape `View_Factors`](#shape-view_factors)
  - [Shape `View_Filters`](#shape-view_filters)
  - [Shape `View_GeneralSettings`](#shape-view_generalsettings)
  - [Shape `View_Indexer`](#shape-view_indexer)
  - [Shape `View_Log`](#shape-view_log)
  - [Shape `View_Stay`](#shape-view_stay)
  - [Shape `Why`](#shape-why)
  - [Shape `Withdraw`](#shape-withdraw)
  - [Shape `Work`](#shape-work)

## Overview

The web UI reads and changes everything through this API, and a script can use the same API with an API key. This part says how a request is admitted and how the calls work together. Below it stands every route with its parameters, its answers and the error codes it can answer.

### Where it is

The API is on port `29300`, under `/api/`, over HTTPS alone. It answers to the names the web UI answers to ([Security](https://github.com/cplieger/seadex-scout/blob/main/docs/hardening.md#what-the-ports-expose)). Over plain HTTP, on port `29302`, a request with a credential or a change gets `403` with the code `auth_https_required`, in the home network too.

The certificate is seadex-scout's own, so a script has to trust it. Give it the file `/data/tls-public/bundle.pem`, such as `curl --cacert bundle.pem`.

The API describes itself with no sign-in\: `/api/reference` is this page, and `/api/openapi.json` is the OpenAPI document for a program. `/.well-known/api-catalog` leads to both, and every API answer names them in a `Link` header.

### Signing a request

A request carries one of two credentials, never both\:

- **A browser session**, the `__Host-seadex_scout_session` cookie that signing in to the web UI sets.
- **An API key**, sent as `Authorization: Bearer <key>`. The owner makes one on the account page, a key with the right `api_keys` makes others, or the server prints one with [`admin create-key`](https://github.com/cplieger/seadex-scout/blob/main/docs/hardening.md#when-you-cannot-sign-in). A feed key is not an API key.

### Rights

The owner may do everything. An API key has the rights ticked for it and no others. Each route asks for one of them, which stands with the route below\:

- `view`\: every read but those of the settings, an override preview and the live lists. Of the settings it reads the section `backups`. A key reads the last-visit mark in `GET /api/bootstrap`, and only a person sets it.
- `triage`\: starting and cancelling checks, checking an entry again, dismissing, hiding, saving, removing and importing overrides.
- `settings`\: reading and saving the sections `checks`, `filters`, `display`, `log` and `general`, saving the section `backups`, the history and the file of the settings, the check of the store, the list and the state of the backups, making one, and choosing their folder.
- `connections`\: reading and saving the sections `sonarr`, `radarr` and `indexer`, their connection tests and the feed keys.
- `api_keys`\: listing, making, renaming and deleting API keys, and the security log.

A request without the right gets `403` with the code `auth_right_required`, which names the right. A right that is taken away counts from the next request. Bringing a backup back, deleting one and saving fewer of them take the owner, who signed in a moment ago, and never a key. A key needs `view` and `settings` to change the section `backups`, since a save takes the tag of a read. A key that saves a smaller number there, or switches a kind of backup on again after `0`, gets `person_required`, and `fields` names each of these numbers. The owner's own account, such as the password, the sessions and the known browsers, takes the owner too. `GET /api/auth/apikeys/self` tells a key what it may do and when it ends, with any right.

### The settings

The settings are nine sections\: `sonarr`, `radarr`, `indexer`, `checks`, `filters`, `display`, `log`, `general` and `backups`. [Configuration](https://github.com/cplieger/seadex-scout/blob/main/docs/configuration.md#every-setting) lists their fields. Each section has calls of its own, which for `sonarr` are\:

- `GET /api/settings/sonarr`\: answers the section's `value`, its `tag`, how each secret is, and who saved it last.
- `PUT /api/settings/sonarr`\: saves the section whole, against its tag, as "Saves and tags" says.
- `POST /api/settings/sonarr/check`\: says what the save would refuse, and saves nothing.
- `POST /api/settings/sonarr/test`\: tests the connection as the save would leave it, as "Testing a connection" says. Only `sonarr`, `radarr` and `indexer` have it.

These are for all sections\:

- `GET /api/settings/sections`\: lists the sections that were saved, and in `missing` what seadex-scout cannot work without\: one of `sonarr` and `radarr`. `confirmed` is `false` while somebody has to confirm the settings.
- `POST /api/settings/confirm`\: says that the settings are right, under the `tag` of that list. Only the owner can, signed in a moment ago. An API key gets `person_required`.
- `GET /api/settings/changes`\: answers who changed which fields and when, newest first, the last 1,000 changes. It never has a value.
- `GET /api/settings/export`\: answers all sections as one JSON file, with no secret in it. It asks for both `settings` and `connections`.
- `POST /api/settings/import/check`\: says what such a file would change, and saves nothing. It asks for both rights too.
- `POST /api/settings/import`\: takes such a file, all of it or nothing. It asks for both rights too.

A save sends every field of the section\:

```json
{
  "value": { "enabled": true, "url": "http://192.0.2.10:8989", "public_url": "" },
  "secrets": { "api_key": "..." }
}
```

A secret never comes back in an answer. `secrets` says how each one is\: `not_set`, `usable`, or `again`, which means that you have to type it again, because it was sealed with another key file or the settings came from a backup. A save that leaves a secret out keeps it. `"clear": ["api_key"]` removes it.

A field that is refused is named in `fields` with its path and a code, such as `value.url` with `address_user_info` for an address with a user name in it.

Ask the check first, with the same file. `changed` and `after` have the fields that would be new with their values, `fields` what the import would refuse, and `warnings` what the app would delete by the new values. Its `tag` goes with the import, as `?tag=`. Then an import of another file, or after somebody has saved something in between, answers `stale_version`, and you check once more.

An import takes the values of the file in the place of those that are there. The sections `log` and `backups` belong to the installation, so an import leaves them as they are and offers the file's values\: `GET /api/settings/log` answers them as `offered` until the next save. The file says which secrets there were, and the answer lists in `secrets_missing` those you have to type. The version of seadex-scout that wrote it takes it, and so does every newer one. A file of a newer version is refused with `settings_file_newer`.

Fewer `keep_days` delete the older finished checks, so such a save takes a person who has signed in or confirmed it a moment ago. An API key is refused with `person_required`, and `fields` names `value.keep_days`. A key may keep them for a longer time. `POST /api/settings/checks/check` says before the save what goes, as the warning `save_deletes` with a `count` and the oldest in `oldest_at`. The first of them goes a day after the save, so a mistyped number can be set right.

After a restore, in a new seadex-scout that finds backups, and after an update that goes by a new number of days, seadex-scout deletes no finished check and no old backup before you have confirmed the settings, and for a day after that. Read `GET /api/settings/sections`, look at the values, then send its `tag` in `If-Match` to `POST /api/settings/confirm`. How many backups stay is not among what comes back\: `GET /api/settings/backups` has the numbers of the backup in `offered`, and they count once you save them. Beside each section that deletes, `deletes` in that list says how many things go and how old the oldest is. When a value has changed since that list, the answer is `stale_version` and nothing is confirmed.

### The settings of the sign-in

How you sign in has settings of its own, which lie beside your account and stay as they are when a backup comes back\:

- `GET` and `PUT /api/signin/address`\: `address`, where you open seadex-scout, or empty, and `aliases`, the further names it answers to.
- `GET` and `PUT /api/signin/factors`\: `second_factor`, whether everybody needs one, `true` at first, and `owner_passwords_only`, which changes nothing in an app with one owner.
- `GET` and `PUT /api/signin/stay`\: `trusted_days`, 7 at first, and `other_minutes`, 30 at first\: how long a sign-in lasts without use.

They are read and saved like the sections above, with a tag, a `check` before the save, `GET /api/signin/changes` for the history, and `GET /api/signin/sections`. A key with the right `settings` reads them. Only the owner saves them, signed in a moment ago, and never a key.

A new `address` is refused with `address_opened_elsewhere` at its field unless you send it from a page that was opened there, so a mistyped name never shuts you out. [Security](https://github.com/cplieger/seadex-scout/blob/main/docs/hardening.md#the-address-of-seadex-scout) says what the address is for.

### What is wrong now

`GET /api/status` answers with a key that has the right `view`, and also while the store cannot be opened. `conditions` lists what is wrong now, and is empty while nothing is\:

```json
{
  "conditions": [
    { "code": "walk_failed", "id": "sonarr", "level": "problem", "since": "2026-11-09T12:00:00Z" }
  ]
}
```

- `code` says what is wrong, and `level` whether it is a `problem` or a `warning`. Problems come first. A later version can have more codes, so let a program show one it does not know as it is.
- `id` names what it is about, such as `sonarr`, and is empty where there is only one.
- `since` is when it began. `facts` has numbers and times where a code has some, such as the room left on a disk.

`GET /api/status/codes/all` lists every code with its meaning. The metric `seadex_scout_condition` is at `1` for each code that stands, but for the two about late checks. `deadline_passed` stands once the time in `seadex_scout_scan_deadline_timestamp_seconds` is over, and `full_check_stale` three days after the time in `seadex_scout_last_full_check_timestamp_seconds`. The alerts compare [these two](https://github.com/cplieger/seadex-scout/blob/main/docs/monitoring.md#metrics) with the clock.

`components` has the state of each part, such as Sonarr's library or the indexer, also while it is fine or only degraded. `GET /api/status/components/{component}` adds its details. `time_zone` is the time zone that seadex-scout goes by. `notices` tells of a restore in the last week, and `work` what runs now and when the next full check comes.

### The backups

- `GET /api/backups/runs`\: lists the backups, the newest first, with what is in each, what no backup holds, and in `asks` what you have to agree to before it comes back.
- `GET /api/backups/state`\: says when the last good one was made, what is wrong, and in `change` how the last restore went.
- `POST /api/backups/make`\: begins a backup and answers the name of the attempt. An API key makes one in 5 minutes.
- `GET /api/backups/attempts/{attempt}`\: says whether that backup is made.
- `POST /api/backups/restore`\: brings a backup back.
- `POST /api/backups/settings`\: brings only the settings of a backup back. The rest stays, and nothing restarts.
- `GET /api/backups/replaced` and `POST /api/backups/back`\: list what an update, a restore or a reset has replaced, and go back to it.
- `POST /api/backups/withdraw`\: takes a restore back that still waits for the restart.
- `DELETE /api/backups/runs/{run}`\: deletes a backup.
- `GET /api/backups/folders` and `POST /api/backups/move`\: list the folders below `/backups`, and choose one for the backups.

A script makes a backup before an update with a key that has the right `settings`, and reads the attempt until it has `ended`\:

```sh
curl --cacert bundle.pem -H "Authorization: Bearer $KEY" -X POST https://192.0.2.10:29300/api/backups/make
```

A restore replaces what was saved since the backup, as the README's [Backups](https://github.com/cplieger/seadex-scout/blob/main/README.md#backups) lists. Send the `run` of the list and a random `wish` of 16 to 64 characters. The answer is `202` with the time in `asked`. seadex-scout then ends, and its next start brings the backup back before it opens the store, so the container needs a restart policy. After that `change` in the state has your `wish` and an `ended`. With `refused` nothing has changed, and the word says why. For a week after a restore `GET /api/status` has a notice `store_restored`. Its `feed_keys_off` says that the feed keys of the backup are off, because the store of that day could not say which of them were revoked since\: make a new one and put it into Sonarr and Radarr.

When the key file went away while seadex-scout runs, only its memory still has the key, and a restart would lose it. So a restore and a way back answer `409` `backup_key_file_gone` until the file is at its path again ([When the key file goes away while seadex-scout runs](https://github.com/cplieger/seadex-scout/blob/main/docs/hardening.md#when-the-key-file-goes-away-while-seadex-scout-runs)).

When the store of today is damaged, `asks` in the list has `today_unreadable:seadex-scout`\: what only that store holds is lost with the restore. To agree, send the same text in `agreed`. Without it the answer is `409` `backup_not_agreed`, and seadex-scout does not end. When the damage shows only at the next start, `refused` says `today_unreadable`. Then send the call again with that text in `agreed` and a new `wish`.

The calls work while the store of the findings cannot be opened, too, so you can bring a backup back then without the command on the server. Type the API keys of Sonarr, Radarr and Prowlarr again after that, because no backup holds a key. `GET /api/status` answers then as well, with what is wrong with the store in `conditions`.

#### A backup in the first setup

While nobody has set seadex-scout up, five of these calls work with the setup code alone. They lie below `/api/backups/setup/`\: `runs`, `state`, `folders`, `move` and `restore`. So you can bring a backup back on a new server without stopping the container. Print the code on the server and send it in the header `X-Auth-Setup-Token`. The calls that set up the account also want `Sec-Fetch-Site`, which a browser sends by itself. The function `setup` sends both here\:

```sh
URL=https://192.0.2.10:29300
CODE=$(docker exec seadex-scout /seadex-scout admin setup-token)
setup() { curl --cacert bundle.pem -H "X-Auth-Setup-Token: $CODE" -H "Sec-Fetch-Site: same-origin" -H "Content-Type: application/json" "$@"; }
```

Read the folders first, and choose the one with your backups, such as `nas`. New backups go there too. Leave this step out if they lie in `data/backups`.

```sh
setup $URL/api/backups/setup/folders
setup -d '{"folder":"nas"}' $URL/api/backups/setup/move
```

Then list the backups, and bring one back by its `run`. Another store made that backup, so you have to agree to `other_store`.

```sh
setup $URL/api/backups/setup/runs
setup -d '{"run":"<run>","wish":"<16 to 64 random characters>","agreed":["other_store"]}' $URL/api/backups/setup/restore
```

After the restart, print a new code, because a restore ends the old one. Then `change` in the state says how it went.

```sh
CODE=$(docker exec seadex-scout /seadex-scout admin setup-token)
setup $URL/api/backups/setup/state
```

At the end set up your account with the new code, in the web UI or with these calls. The first answers a `ticket`. The second takes it and answers the `uri` that you add to your authenticator app. The third takes the `ticket` and a code of the app, and answers your recovery code.

```sh
setup -d "{\"username\":\"anna@example.com\",\"password\":\"<your password>\",\"token\":\"$CODE\"}" $URL/api/auth/setup/password
setup -d '{"ticket":"<ticket>"}' $URL/api/auth/pending/totp/begin
setup -d '{"ticket":"<ticket>","code":"<code of the app>"}' $URL/api/auth/pending/totp/finish
```

A call without the code, or with a wrong one, gets `403` `auth_setup_refused`, and so does every call once seadex-scout has an account. `reason` says which it was. Do not send `Account-Expect` with these calls, because nobody has an account yet.

### Refusals

A request the gate refuses runs nothing\:

- `401` `auth_required`\: no session and no key. The answer carries `WWW-Authenticate`.
- `401` `auth_session_expired`\: the session ended.
- `401` `auth_key_invalid`\: the key is unknown, revoked or expired.
- `400` `auth_mixed_credentials`\: a session and a key on one request.
- `403` `auth_right_required`\: the key does not have the right.
- `403` `person_required`\: a key on a route for the owner alone.
- `403` `auth_recent_auth_required`\: the owner has not signed in recently enough.
- `403` `auth_setup_refused`\: a call of the first setup without the right setup code, or after the setup.
- `403` `auth_https_required`\: a credential or a change over plain HTTP.
- `429` `rate_limited`\: the key is over its request rate. Wait the `Retry-After` delay.
- `429` `held_limit`\: for the live lists only, 16 lines are already open for this session or key, or 64 in all. Close one, then reconnect.
- `503` `accounts_unavailable`\: the accounts cannot be read. Retry after `Retry-After`.
- `503` `auth_second_factor_unavailable`\: the key file is gone or cannot be used, so no code of an authenticator app can be checked. [Put it back](https://github.com/cplieger/seadex-scout/blob/main/docs/hardening.md#when-the-key-file-is-gone).

Every error answer is JSON in one shape\: `code`, `message`, `remediation` and `request_id`, plus `reason`, `fields`, `retry_after_ms` or `detail` where the code has them. In the OpenAPI document, each route's error answers list the codes it can answer, with their status and remediation, under `x-error-codes`.

### Lists

The activity log (`GET /api/activity`) and the releases list (`GET /api/releases`) answer one page at a time, newest first. `limit` sets the page size, 1 to 200, and is 50 when absent. A page answers\:

- `items`, the page's rows;
- `offset`, the number of rows before the page's first, and `total`, the number matching the query, both counted in the same read as the page;
- `next_cursor`, absent on the last page, and `prev_cursor`, absent on the first.

To read the next or the previous page, send the same query with `cursor` set to that value. Rows added while you page, and rows that change (a grab whose state moves on), arrive above the first page. The pages you follow never repeat a row. A cursor opens only on the list and the query it was read for, for the person or the key that read it, and stops opening when seadex-scout restarts and after 24 hours. Any other cursor gets `400` `cursor_invalid`\: read the list again without one.

The activity log's `kind` takes `pass` or `grab`, one `kind=` per kind, in any order\: `kind=pass&kind=grab` keeps runs and grab records. A value outside these, or a parameter the route does not list, gets `400` `bad_query`. The releases list's `status` works the same way, one `status=` per status\: `status=not_grabbed&status=unknown` keeps copies with no grab record and copies whose arr's history cannot be read.

### The library

`GET /api/library` answers the copies a query matches, one page at a time, in the same page shape as the lists above. Each row is a copy with its judgement, its grab record, its dismissal while one is in force, and `new`, whether it changed since your last-visit mark. Its `monitored` is `true` when Sonarr or Radarr monitors the title and something of what the copy covers\: the movie, its season or an episode of it, one of its own episodes or specials, or for a whole series one of its seasons. It is `false` when the title or all of that is not monitored, and absent when no check has read it, as on a hidden copy. It never changes a verdict or a finding. `upgrade` is the release a finding recommends\: its `group`, `tracker`, `url`, `revision`, `kind`, `resolution` and `dual_audio`. Its `bytes` is the size of the whole download, which can be several torrents, and `current_bytes` the size of your files it replaces. A size that is not known is absent, and a copy without a finding has no `upgrade`. The query takes these parameters, each optional; a list-valued one takes one parameter per value, in any order\:

- `need`\: `any`, or one `need=` per group\: `upgrade`, `manual`, `maybe`, `withheld`. Without it\: every copy.
- `alt`\: `1` or `0`, to count or not to count an upgrade over a copy you hold as an alt. Without it\: your display settings.
- `seen`\: `new` or `changed` since your last-visit mark, or one `seen=` per change\: `resolved`, `verdict`, `cleared`, `added`, `hidden`, `kept`. Without it\: no last-visit filter.
- `q`\: words, each of which has to stand somewhere in the title, another title or a release group, without case and accents, or an exact AniList id. Words in double quotes are found as they stand. Without it\: no text filter.
- `arr`, `verdict`, `action`\: one code per parameter. Without it\: any.
- `special`\: `1` or `0`. Without it\: any.
- `monitored`\: `1` or `0`; neither lists a copy whose `monitored` is absent. Without it\: any.
- `ignored`, `dismissed`\: `1` for only the copies of ignored entries, or only the copies with a dismissal in force. Without it\: listed, and left out of every `need` group and of `seen=new`.
- `hidden`\: `1` for only the copies the matcher hides. Without it\: left out.
- `changes`\: a `seq` that the save of an override answered, for the copies that save changed and no later write changed again. Without it\: no such filter.
- `sort`\: `title`, `arr`, `verdict`, `action`, `size`, `change` or `special`, with a `-` prefix for descending. `size` is `bytes` less `current_bytes` of the `upgrade`, and copies where one is not known come last in either direction. Without it\: the most actionable first\: by verdict then title, or with `need` set, new copies first, then newer revisions, then the larger size change. With `q` set\: an equal AniList id first, then titles starting with the text.

`GET /api/library/counts` takes the same query without `sort`, `limit` or `cursor`, and answers `total`, the copies the matcher does not hide, `matched`, the copies the query matches, and `facets`\: for each filter group, the count each of its values would match with that group's own filter replaced by the value and every other filter kept. A page's `total` at a facet value's query equals that facet's count in the same read.

`GET /api/library/export` answers every copy the query matches, in its order, as one file download. Its name tells when it was made and when the last full check that compared your library ended, with `-partial` when that check could not read everything. It takes the query with `sort` but no `limit` or `cursor`, and `format`, required\: `csv` (codes), `md` (a Markdown table in the on-screen words) or `json`. `with_hidden=1` adds, after them, the copies `hidden=1` lists under the same query, each with its `hidden_reason`.

- `json` is `{"generated_at": "...", "last_check": {"ended": "...", "outcome": "ok"}, "last_whole_check": "...", "copies": [...], "schema_version": 2}`. `last_check` is the last full check that compared your library. Its `outcome` is `ok`, or `degraded` when it could not read everything, with `reasons`, the codes of its row in the activity log, and `missing`, what it could not read\: `seadex`, `map`, `anilist`, `library:sonarr` for a whole library, and `title:sonarr:7` for a title by its id there, or with the id `0` when it listed none. All of that stands as it was last read. `last_whole_check` is when the last full check ended that could read everything. `later_check` is there when a later full check ended without comparing anything. Each of them is absent when there was none, or when its row is older than the history you keep. Each copy has the fields `GET /api/library` answers for it, without `id`, `version`, `state_seq`, `grab` and `new`. It adds `special`, `arr_url`, the title's page in Sonarr or Radarr, and `seadex_url`, the entry's page on SeaDex.
- `csv` has one line for each copy, with the same codes. `seadex_best` lists the groups SeaDex recommends and `notes` what is wrong with each of them, both in the same order and separated by `;`. A group whose release has no note reads `none`, and `notes` is empty when no group has one. The columns that begin with `upgrade_` hold the fields of `upgrade`. `reason` says why a copy was not compared or not announced. A cell that a spreadsheet would run as a formula begins with `'`.
- `md` begins with when it was made, when the last full check ended, what that check could not read and, in that case, when the last whole one ended. Then comes the number of copies at each judgement, and a table for each judgement, the one with the most to do first, and explains its words at the end. Beside the group it recommends it says what the upgrade downloads and replaces, such as `(24 GB for 12 GB)`.

```json
{
  "copies": [
    {
      "arr_url": "http://192.0.2.10:8989/series/example-show",
      "seadex_url": "https://seadex.moe/1/",
      "title": "Example Show",
      "shape": "judged",
      "verdict": "have_older_revision",
      "action": "newer_revision",
      "arr": "sonarr",
      "matched_by": "mapping",
      "holds": { "bytes": 1503238553, "episodes": 1, "revision": "v1", "newest_revision": "v2", "groups": ["Group"] },
      "seadex": [
        { "group": "Group", "tracker": "Nyaa", "url": "https://nyaa.si/view/1", "best": true },
        { "group": "Other", "tracker": "Nyaa", "url": "https://nyaa.si/view/2", "notes": ["broken"], "best": true }
      ],
      "scope": { "kind": "episodes", "episodes": [{ "season": 0, "episode": 1 }, { "season": 0, "episode": 2 }], "missing": [{ "season": 0, "episode": 2 }] },
      "al_id": 1,
      "special": true
    }
  ],
  "schema_version": 2
}
```

The example leaves some fields out. What a copy says of the releases SeaDex lists\:

- `seadex[].notes`\: what is wrong with the release, left out when nothing is. `broken` and `incomplete` are SeaDex's own marks. `url_error` is an address in SeaDex's record that is no page of its tracker, and `unknown_tracker` a tracker this version does not know. `unobtainable` has no usable link, or is on a tracker you do not use. `filtered` has a tag that your filters keep out of the report.
- `hidden_animebytes`\: how many of the best releases are left out because AnimeBytes is off in the filters.
- `holds.newest_revision`\: the newest revision SeaDex lists of a group that you hold at the older `holds.revision`.
- `scope.missing`\: the episodes of the entry without a file.
- `series_anilist_ids`\: the AniList entries Sonarr links the series to, on a copy that is not compared because this entry is not among them.

### Saves and tags

Each section of the settings and each override is saved against the copy you read, so a save never overwrites a change made since. The read answers a `tag`\: each section (such as `GET /api/settings/sonarr`), each row of `GET /api/overrides/all`, an entry's `override_tag` (`GET /api/entries/{al_id}`), and the preview of an override (`POST /api/overrides/{al_id}/preview`), which a new override's first save sends. Each save answers the new tag. Send the tag back quoted in `If-Match`, such as `If-Match: "VZGW6CP4Q7VC6XCIEQXDJXWTIZ"`, on the save of a section, such as `PUT /api/settings/sonarr`, on `PUT /api/overrides/{al_id}` and on `DELETE /api/overrides/{al_id}`. A tag is opaque text\: compare it whole and never build one.

- `428` `if_match_required`\: the save sent no `If-Match`.
- `400` `if_match_invalid`\: `If-Match` is not one quoted tag.
- `412` `stale_version`\: the row changed since the read. Read it again, reapply the change and resend.

A refused save changes nothing. The same save sent again after a lost answer is done once\: seadex-scout answers it with what is stored now. A removal sent again answers `404`.

### Hearing that a list changed

Each read answers the header `List-Version`, which names the lists it shows and at which version each is. The OpenAPI document names the lists of each read under `x-changes`. `GET /api/lists/live?kind=library&kind=settings` holds a line open and says at which version these lists are\: at once, after each change, and at least every 15 seconds. `GET /api/lists/now?kind=library&kind=settings` says it once. A list at another version than the one you read is read again. The line says that a list changed, never what in it. A list the caller may not read is missing. The line ends with its session or key, and when the caller's rights change.

The lists `library`, `activity` and `start` also move when the owner marks something as seen. Each section of the settings is a list of its own, such as `settings_sonarr`, which takes the right for that section. A save also moves `settings`, `library`, `start`, `feed`, `tags`, `arr_tags` and `health`.

### Writes from a script

A key sends no `Account-Expect` header. The web UI sends one with each write, naming the account its page was read for, so a page left open while another account signs in on that browser is refused `409` `account_mismatch` instead of acting as the new account.

A write may name the API version it was built against in `Wire-Version`. A write naming another version than the server's gets `409` `wire_mismatch` and runs nothing; a write naming none runs.

Verifying an entry (`POST /api/entries/{al_id}/verify`) only reads. It asks the arrs for each of the entry's items and stores nothing. When an item changed or is gone, it queues the entry's re-check, and that pass stores the change. If that re-check or a full check is already waiting or running, nothing new is queued and the answer is still `200`; open the entry again once a running check ends.

### Calls that failed

A failed call to Sonarr or Radarr is a `failure` with its `code` and, where the call itself failed, a `sentence` you can show as it is, such as `Nothing answers at the server's address and port.` It holds no address, no name and no key. Its words can change in any release, so let a program read `code`, `cause` and `status`. `GET /api/status` tells the last failed call to Prowlarr, SeaDex, AniList and animap the same way in `call`, with a `sentence` and, where it is known, the `cause`. Its `work.next_full_check` is when the next full check comes by itself, absent while one is due. After a check that could not read Sonarr, Radarr or SeaDex, one comes sooner once they answer again.

### Testing a connection

`POST /api/settings/sonarr/test`, `/api/settings/radarr/test` and `/api/settings/indexer/test` take what a save of the section takes, and save nothing. A key you leave out is the stored one, also for another address, because whoever may test may save that address too. A test with no address or no key gets `400` `invalid_body`, naming the field.

Each test writes one log line before anything is sent, whatever the log level. It names the section and each address as scheme, host and port, unless that text holds a secret seadex-scout holds. When the line cannot be written, nothing is sent. A second test of the same section within 10 seconds gets `429` `cooldown_active`.

For Sonarr and Radarr, the `outcome` is `connected`, with the `version`, the API generation and the size of the library in `items` (or `list_failure` when the list call failed), or `failed`, with the `failure` and, when the check named one, the `reason` that says what to fix\: `key`, `base_path`, `url`, `wrong_app`, `unsupported`, `not_arr_api` or `server`. The detection and the list stop at a deadline 25 seconds after the check starts. The wait for the connection slot, and the attempt to clear the key's records after a pass, stop 27 seconds after it.

For the indexer, `checks` has one entry for each address you sent, with its `outcome` and, when it failed, a `class` (`credentials`, `rate_limited`, `malformed`, `rejected` or `unavailable`), the HTTP `status` and why the call failed in `call`. The test asks Prowlarr what the indexer can do, which asks no tracker.

A passing test of exactly what is saved also clears a key seadex-scout had stopped sending after it was refused, unless the arr's list call still has the key refused. A test of anything else keeps nothing it learned.

## Shared concepts

### The error envelope

Every refusal is one JSON object of at most 65,536 bytes (`MaxEnvelopeBytes` in Go, `MAX_ENVELOPE_BYTES` in TypeScript), decoded from its bytes by the same rules in Go (`DecodeEnvelope`) and TypeScript (`decodeEnvelope`)\: UTF-8 text with no byte order mark, nested at most 10,000 deep, naming no member twice in any object ([RFC 7493](https://www.rfc-editor.org/rfc/rfc7493) section 2.3), and each integer member a number whose exact value is a whole number, so `1.5e3` is 1500 and `1.00000000000000001` is no `retry_after_ms`. A reader reads an error body to that budget at most and treats a longer one as a failed read; the binder cuts a refusal's `fields` to fit it. The budget is apart from any download limit.

Its members are\:

- `code`\: required, one or more lowercase ASCII letters, digits and `_`.
- `message`\: required, at most 4 KiB.
- `remediation`\: required, at most 4 KiB.
- `request_id`\: required, this request's id, except that a replayed answer keeps the first request's.
- `reason`\: optional, the same grammar as `code`, at most 64 bytes.
- `fields`\: optional, at most 100 entries of `path`, `code`, `message` and, only on code `range`, `range`\: `of` (`value`, `characters`, `bytes` or `items`) with optional `min` and `max`, integers within ±(2^53 - 1) and `min` at most `max`. The writer writes a `path` in errcode's grammar (dotted members, each an ASCII letter then letters, digits and `_` in the case the row declares, each with optional `[...]` elements of 1 to 128 bytes), a `code` that is one of errcode's eight field codes or a code of the row's union, and the `message` itself\: one fixed sentence per field code, or the row code's remediation.
- `retry_after_ms`\: optional, an integer from 0 to 2^53 - 1.
- `upstream`\: optional, the other service behind a failure\: `service`, required, in the same grammar, and `status`, optional, from 100 to 599.
- `detail`\: optional, the code's typed detail\: a JSON object with at most 100 members per object and 100 items per array, nested at most 8 deep (the detail itself is 1), at most 4 KiB as RFC 8785 encodes it, and every string, member names included, one line of at most 512 bytes.

A known member present as `null` breaks its rule, and an unknown member is ignored, `null` or not. `internal_error` carries the message `internal error` and no optional member. The binder answers `internal_not_run` (500, `no_effect`) for a failure it knows had no effect, such as a reader's or a store lookup's panic before the handler ran, or an admission its row cannot take, so `internal_error` always means the request may have run. On a `Keyed` row, a panic while the request is read into the row's types is settled with the run, and answers `outcome_unknown` unless settlement finds a record of the run's credential and request ([Idempotency](https://github.com/cplieger/go/blob/dev/httpwire/docs/binder.md#idempotency)). [Answers and errors](https://github.com/cplieger/go/blob/dev/httpwire/docs/binder.md#answers-and-errors), in the server's guide, says when the server answers one code in place of another. No member carries another service's text\: a handler words a reason itself, in `message`, a `reason` or a typed `detail`, from facts it checked.

A refusal sent as written before the binder reads a `Keyed` row's idempotency slot carries `pre_lookup` in the document's `x-error-codes`\: it reports nothing about the key, so a resend under the same key may run. Whether the request had an effect is `no_effect`'s alone, which a `pre_lookup` code may lack, such as a guard's throttle that still counts the request. A `Keyed` row's own code is never `pre_lookup`.

`outcome_unknown` (502) answers a write whose effect is not known\: it may have run. A client sends an operation whose `x-resend` is `key` or `tag` again by itself, as "Sending a write again" says; of any other, and when that time is over, the person reads the result before sending it again. A row's union holds it exactly when the row can answer it. On a `Keyed` row the binder answers it to a run whose outcome the store does not establish, and a resend under the key replays the record that run committed or runs once more; it is httpwire's own code, never kept from a handler. Any other write answers it through an `Owners` mapping that sends a store's unknown-commit error to it. A row that records an outside write's state answers a success naming that state, and `outcome_unknown` only when nobody knows whether that record was saved.

`action_unresolved` (409, `no_effect`) is a handler's refusal of a press while an earlier act on the same object has no settled outcome (app API layer guide 4.7); httpwire never answers it on its own. Its detail, `ActionUnresolved` in Go, carries `action_id`, the row that holds that act's state, and `since`, the time of the press it waits on. The code has no fixed delay\: an answer carries `retry_after_ms` and `Retry-After` when the handler sets `Error.RetryAfter` to the time left in the act's bound. An app's catalog set may give it other words but not another detail type. A `Keyed` row's handler that answers it keeps it, so a resend under the key replays it.

### The wire version

Every answer carries `Wire-Version`, the API's version as two numbers such as `3.4`, whatever a handler set. The first number grows when a client built for the version before can no longer rely on the API, and the second when something is added. So a client built for 3.4 works with 3.4 and every later 3 version, and neither with 3.3 nor with 4.0. A corrected text raises neither number. The row `document.version`, where the API serves it, answers the same number as JSON without a sign-in.

A write may name in `Wire-Version` the version its client was built for, and a `Keyed` write must. A version this API does not serve answers `wire_mismatch` (409), and so do a `Keyed` write naming none, a value that is no version, and two values that differ. Any other write naming none passes, whatever version the API has. The binder answers `wire_mismatch` before any handler, so it says that this request did nothing, and a client reads it with `no_effect` and `pre_lookup` whatever the document says. Any other answer to a write whose client this API does not serve is unknown to that client.

A `Keyed` write sent again gets its kept answer after an update of the server too, also from a version that no longer serves its client, and that answer carries the `Wire-Version` the request names. The version is part of what makes two requests the same, so a client built for 3.5 or 4.0 never gets an answer kept for one built for 3.4, which it may not be able to read. A `Keyed` write for a version this API does not serve is refused only once its key's lookup found no kept answer, so what the lookup itself refuses comes first. The refusal says nothing about an earlier request with the same key.

### Request ids

`X-Request-Id` goes both ways. An API answers with its context's id when that is valid, else the request's first `X-Request-Id` when that is valid, else a fresh one; a `Keyed` row's request always gets a fresh one, never the inbound one. A refusal written in front of the APIs, as `ListenerResponder` writes one, or by `Catalog.WriteError` outside an API reads no inbound header\: its id is the context's when valid, else the valid id the response already holds when it holds only one, else a fresh one. Every answer's `X-Request-Id` is this request's id, whatever a handler set, and a refusal's `request_id` is the same id, except that a replayed answer's body keeps the first request's.

### Accounts

`Account-Expect` is a request header\: one sf-string naming the account the request was built for, `""` signed out. A `Public` row ignores it. On any other row, a malformed one, two field lines, one naming another account than the principal's, `""` from a principal that is not signed out (an API key included), any value from a principal with no account hint, or none on a session's write, on a session's check of a WebSocket or on any write to a row that signs a principal in or out, answers `account_mismatch` (409); any other request naming none passes. A page can give a WebSocket no header, so a session names the account in its address, as `account_expect` with the account hint alone and no quotes; none, another one or two of them answer `account_mismatch` too. A row with `x-admitted-by` is checked by the adapter that member names. It holds a request that carries a session or an API key to the same rules, on a `Public` row too where it acts on that session, such as a sign-out. It asks for no account where nobody is known yet, such as at a sign-in.

`Account-Hint` is an answer header\: an sf-string naming a protected row's session account, `""` for a key or an anonymous principal, on every answer written once the principal is resolved, a replay, the guard's refusal and `account_mismatch` included, whatever a handler set. A sign-in or sign-out answer names the account it leaves signed in. An answer of a row with `x-admitted-by` carries it once the adapter has found the session or the key. A `Public` row reads no account, so its other answers carry none, and the client keeps the hint it last read; so does an answer written before the principal is resolved (the client floor, routing, the cross-origin check) and an `accounts_unavailable` the guard answers at admission.

### Request bodies

A row takes no request body, a JSON body or a bytes body of the media types its operation's `requestBody` lists. A bytes body is required\: an empty one answers `bad_body` (400) before the handler runs. One sent as another media type, or with two `Content-Type` field lines, answers `unsupported_media_type` (415); one declaring a length over the row's cap answers `body_too_large` (413) before the handler runs, and one that passes the cap while the handler reads it `upload_over_cap` (413, which may have run).

A JSON body is sent with `Content-Type: application/json` (a charset, if given, is `utf-8`); anything else answers `unsupported_media_type` (415). It must be one JSON value of UTF-8 text naming no member twice ([RFC 8259](https://www.rfc-editor.org/rfc/rfc8259) sections 4 and 8\: an unpaired surrogate escape is refused too), else `bad_body`; a Unicode noncharacter, literal or escaped, is admitted as sent. It is then decoded into the row's type, which admits no member the type does not declare, and a refusal there answers `invalid_body` (400). No answer repeats a name the sender made up\: an unknown member answers `unknown` at the object that holds it, and the `message` lists up to 20 of the names one such object takes, the body itself before any object in it, and an entry of a map under a key the server did not understand is named by its place in the body, `labels[#3]` for the third. A path value outside its type answers `invalid_path` (404). A query that breaks its row's types answers `bad_query` (400). An unknown parameter is not repeated either\: the `message` lists the ones the row takes. Its `fields` hold at most 100 entries, one for each refused parameter or item whose path the envelope can carry, and fewer when the envelope's byte bound needs it. On a row that declares a query, a query string that does not parse answers `bad_query` with no `fields`.

### Pages

A List row's query takes `cursor` (at most 1,416 bytes) and `limit` (1 to 200, 50 when absent). Its answer is\:

```json
{"items": [{"id": "j1"}, {"id": "j2"}], "offset": 2, "total": 5, "next_cursor": "...", "prev_cursor": "..."}
```

`offset` is the count of items before the page's first and `total` the count matching the query at this read, at most 999,999,999,999,999. `prev_cursor` is absent exactly when `offset` is 0, and `next_cursor` exactly when the page ends at `total`. A `prev_cursor` answers the `limit` items before the page in list order, or the first page when fewer precede it. The server refuses, as `internal_error`, a page that breaks these rules, a page holding more items than the request's `limit`, and a page with no items that names a `next_cursor`, which a client following cursors would read forever.

A cursor is a [go/sealed](https://github.com/cplieger/go/tree/dev/core/sealed) value that expires in 24 hours\: its payload is a direction byte and a position of at most 1,024 bytes, so a cursor is at most `sealed.ExpiringLen(1 + 1,024)`, 1,416 bytes. Its purpose binds it to the row's name and the route the API registers it at (its method and full path, including any prefix the row is served under), the values of the row's path wildcards as routed, the query parameters other than the page's and `counts` as `url.ParseQuery` gives them, before they convert to the row's fields (a declared set sorted, its repeats dropped) and the request headers the row declares as received, on a row that is not `Public` the owner `WithCursorOwner` names for the principal, so only a principal it names the same owner for opens it, and the SHA-256 of the bind\: a value of the structure the handler walks, such as the generation of the table or index it pages, or nil, so a cursor opens only while the bind has the value it was sealed under. A cursor that does not open, being invalid, longer than 1,416 bytes, expired or sealed for other bindings, answers `cursor_invalid`, and the client drops the cursor and reads the list again from its first page\: the same cursor sent again is refused again while its cause holds. Cursors also stop opening after a key rotation, and at a restart when the server keeps no key ([`WithSealer`](https://pkg.go.dev/github.com/cplieger/go/httpwire#WithSealer)). A sealer that holds no key, such as the `Sealer` of a key file not yet created or already closed, answers a list read whose path, query and headers pass their checks `sealing_key_unavailable` (503) before its handler runs and before the cursor's length is checked. When the key is lost after that check, [`OpenCursor`](https://pkg.go.dev/github.com/cplieger/go/httpwire#Call.OpenCursor) answers it to a read that sent a cursor. The client retries with the same cursor after the wait; the code is `no_effect` and `pre_lookup`, and every `List` row's union holds it. No other row holds it. A key lost once the cursor is open, or on a read that sent none, makes `SealNext` and `SealPrev` return an error. A handler that returns it answers `internal_error` unless the server maps that error. A handler that answers a success without opening the cursor its request sent, or a `cursor_invalid` or `sealing_key_unavailable` that `OpenCursor` did not issue, answers `internal_error`.

[`Seal`](https://pkg.go.dev/github.com/cplieger/go/httpwire#Seal) and [`Open`](https://pkg.go.dev/github.com/cplieger/go/httpwire#Open) use the same sealer for a handle bound to one purpose and one credential, which opens until the ttl `Seal` was given.

### Searching, sorting and counting a list

Every list that can be searched, sorted or counted takes the same query parameters. Each operation names those that it has.

- **`q`** is what a person types, 1 to 256 bytes. Each word of it has to stand somewhere in the fields that `x-searches` names, as a part of a word too, in any order. Case, accents and apostrophes make no difference\: `pokemon` finds "Pokémon", and `oceans` finds "Ocean's". What stands in double quotes is one piece\: `"no restarts" january`. An operation without `x-searches` says in its description how it finds.
- **`sort`** is the name of an order. It goes up, and with `-` in front of it down\: `title` is A to Z, `-updated` is the newest first. Without it a list has the first order that the parameter lists. `match` has the best hits of `q` first. A list that has it takes it on its own while there is a `q`, and without one it is the first other order.
- **A filter** that takes several values has its name repeated\: `state=open&state=merged` finds both. Yes and no are `true` and `false`, and a filter that is left out filters nothing.
- **From and to** end in `_from` and `_to`, and both include the value they name\: `updated_from=2026-12-28T00:00:00Z`.
- **`counts=true`** asks for the numbers behind the filters. `counts.state.open` is how many rows there would be with `state=open` in place of the filter `state` that was sent, while everything else stays. Of a filter with more than 100 values the most frequent are counted, and `counts_more` names it. The numbers of one filter need not add up to `total`, since a row can have several values. A client that wants the numbers alone sends `limit=1`.

A cursor belongs to its `q`, `sort` and filters. With others it answers `cursor_invalid`, so a client that changes one of them reads from the first page. `counts` can differ between two pages.

### Tags and If-Match

An `IfMatch` row takes one `If-Match` header holding one quoted tag\: missing is `if_match_required` (428), malformed `if_match_invalid`, another tag `stale_version` (412).

Every write that lands gives a new tag, also a write that changes nothing, and no two states ever have one tag\: not after a value was changed back, not when a new thing takes the name of a removed one, and not after an older file is restored. Tags drawn at random do that by themselves. A counter in the file gives its numbers out a second time after a restore, so its tags carry a random part that each start of the app draws anew for the tags it gives. A restart leaves the tags that are there as they are.

A tag is the store's own text, opaque to httpwire\: any run of visible ASCII other than `"` (an RFC 9110 section 8.8.3 strong entity-tag's characters, obs-text left out), sent inside `If-Match`'s quotes and answered in a read's `tag` field. httpwire hands an `IfMatch` row's handler the text inside the quotes, and the handler answers `stale_version` unless it equals the store's current tag byte for byte. A write that a client sends again after a lost answer names the tag of its first sending. The handler knows it by `httpwire.Attempt`, runs nothing, and answers a success with the tag that the thing has now.

### Sending a write again

A connection can break after the server ran a write and before its answer arrives, so the client does not know whether the write happened. `x-resend` on each operation that writes says in `by` how a client sends the write again on its own\:

- `key`\: the operation takes an `Idempotency-Key`. The client sends the request again with the same key until half of the window in `x-idempotency` has passed.
- `tag`\: the operation is a `PUT` or a `DELETE` under `If-Match` that takes JSON or no body and asks for a sign-in or a key. The client sends the request again with the same tag for up to 2 minutes.
- `never`\: the client does not send the write again on its own.

The time counts from the first sending. Every sending is the same request\: the same path, query, `Wire-Version` and headers of the operation, the same bytes of the body, and the same key or tag. It comes from the same sign-in or API key, whose cookie or secret may have been renewed in between. The client waits 1 second before the second sending and doubles the wait each time. Where an answer gives a longer `retry_after_ms`, it waits that long. It looks at the time right before each sending, and a wait that would last longer than the time that is left ends the write. A computer that slept can have two clocks that disagree, so the client goes by the one that says more time has passed.

The server runs such a write at most once. A repeat gets a success as the first sending did\: under a key the kept answer, under a tag one with the tag that the thing has now. A `DELETE` that is sent again under its tag gets the code in `gone`. The server knows a repeat under a tag only while no later write changed the thing\: after one, it answers `stale_version`.

What came back says what the client does next with a write of `key` or `tag`\:

- No answer within the client's own limit, such as 30 seconds, an answer that breaks off, a 502, 503 or 504 that is no error envelope, or `outcome_unknown`\: it sends the write again.
- `idempotency_in_flight`, `store_unavailable`, or a 429 or 503 whose code has both `no_effect` and `pre_lookup`\: it sends the write again. These are about the server at this moment. A refusal of the app's own, such as a full queue, is an answer and ends the write.
- A success that the operation declares\: the write is done.
- The code that `x-resend` names in `gone`, on a `DELETE` that was sent before\: the thing is not there, so the write is done. On the first sending it is a refusal as any other.
- Any other refusal ends the write, and the client shows what it names. `action_unresolved` is one\: it names an act that is still going on.
- Anything else ends the write too, such as a redirect or a web page that a proxy sent. The client follows no redirect.

A write that ended without a success, or whose time is over, did nothing only if every sending got a refusal with `no_effect` other than `idempotency_in_flight`. The client then shows the last one. In every other case the write may have run\: the client says so, and reads what is there now. The same holds for a write of `never` after its one sending.

### Streams and live lists

A `Stream` row answers `text/event-stream`, the [server-sent events](https://html.spec.whatwg.org/multipage/server-sent-events.html) format. Its operation's 200 lists each event it sends under `x-events`, with the event's name and the schema of its `data`, one JSON value. httpwire does not write or check an event\: the server's publisher keeps each event's `data` within its schema's bounds and writes its sets sorted by wire text, repeats dropped.

A page learns that a list changed by the list's version. Every 2xx, 404 and 410 of a read that names lists (`x-changes`) carries `List-Version`, an [RFC 9651](https://www.rfc-editor.org/rfc/rfc9651) dictionary with the version of each, such as `tasks="7KQ2M9XW4RTB.41"`, taken before the rows were read. `lists.live` says at which version each list the client asks for is\: when the stream opens, after each change, and at least every 15 seconds. `lists.now` answers the same once. A client compares the two versions, and reads the list again when they differ. The part of a version before the first dot names the run of the server. When a read has another one than the last word of the stream, that stream leads to a server that is gone, and the client opens a new one. A version says nothing else, and the higher of two is not the newer one. A list missing from what they say may not be read by the caller.

### Caching, waits and HTTP versions

Every answer carries `Cache-Control: no-store`, refusals, replays and bodiless answers included, whatever a handler set; a stream its producer writes carries `Cache-Control: no-store, no-transform`, so no compliant proxy transforms its events; one may still buffer them.

A refusal that carries a wait carries `Retry-After` in whole seconds, rounded up; the envelope's `retry_after_ms` gives the wait in milliseconds, rounded up. Every 429 has one. A `Retry-After` set in front of the server's writer, such as by a listener-wide rate limiter, can come with no `retry_after_ms`. The server's guide, [Answers and errors](https://github.com/cplieger/go/blob/dev/httpwire/docs/binder.md#answers-and-errors), says when a refusal carries a wait.

A row may also take request headers of its own, each an `in: header` parameter of its operation. A header name matches in any case. Each takes one value, and a required one missing, one sent twice, or a value outside its schema answers `bad_header` (400) with no `fields`, since a header name is never a field path. A header the server's sign-in check reads is an `in: header` parameter too, and that check refuses it with a code of its own in the operation's `x-error-codes`. Where only some callers send it, `x-principal-kinds` names them\: a sign-in session, an API key, or both. No row takes `Wire-Version`, `Wire-Passive`, `Account-Expect`, `X-Request-Id`, `Idempotency-Key`, `If-Match`, `If-None-Match`, a credential, body framing or connection header, or `Client-Version` as its own.

A client sends `Wire-Passive: ?1` on a read it starts on its own, such as reading a list again because it changed, so the server counts the read as a poll, not as the person's activity. The first read when a view opens and a read the person asks for carry none. Only `?1` marks a read passive; the app's guard decides what counts as activity. Every row accepts it, and it changes nothing in the answer.

A `Raw` row answers over HTTP/1.1 or HTTP/2 only\: an HTTP/1.0 request to one answers `http11_required` (426, `no_effect` and `pre_lookup`) with `Upgrade: HTTP/1.1` and `Connection: Upgrade, close`, since HTTP/1.0 reads a closed connection as the answer's end and a cut download would read as whole. Every other row serves HTTP/1.0.

### How the TypeScript client reads an answer

`clientRequest` answers by the first of these rules that applies, and a failure is returned, never thrown.

#### Rule 1

`invalid`, with nothing sent\: an `undefined` spec; a spec whose method and path, as URL parsing resolves it with its dot segments, do not match its `route` (a HEAD matches its GET row's route, each `{name}` one non-empty segment, the path on the page's origin without userinfo); an `answers` status outside 2xx, `ifNoneMatch` on a method other than GET, a header `Headers` refuses, one named twice in any case, or one the transport sets; `replay` on a GET or HEAD, beside `setsAccount` or `ifNoneMatch`, or with a bytes body or answer; a `wire` that is not 16 lowercase hex digits; and an `opts.expect` that is no sf-string.

#### Rule 2

`network`, `timeout`, `cancelled`\: `network` and `timeout` mean no answer arrived; `cancelled` is the caller's signal firing, or an answer discarded because the signed-in account changed during the call (any answer to a read, or a write's 2xx or 3xx). `sent` is false only when the signal or the timeout had already fired before `fetch` was called; on a write, `sent: true` leaves the outcome unknown.

#### Rule 3

A redirect, either the browser's opaque one (the status-0 answer with no headers that is all `redirect: "manual"` lets a script see) or the 301, 302, 303, 307 or 308 itself in a runtime that does not filter it, such as Node\: `unexpected`, status 0.

#### Rule 4

Authority, before any success, 304 or envelope. Rules 5 to 7 read only an answer carrying a well-formed `Wire-Version`, which on a write must equal the spec's `wire` it sent. An answer with none, a malformed one, two combined (`a, b`), or on a write one other than the spec's `wire`, is `unexpected` with its status, a 304 or an envelope included. The one exception is a write's JSON 409 under another well-formed version whose envelope's code is `wire_mismatch`\: the binder answers it before any handler under every version, so it is `http` and the write ran nothing. A well-formed other version on a GET or HEAD is accepted and tells the page a new API version is out. The listener's own refusals in front of the API, such as `non_canonical_path` or `host_not_allowed`, carry the API's version when the app builds its writers with httpwire's `api.Responder()`, so they read as `http` like a row's own.

#### Rule 5

304 to a spec carrying `ifNoneMatch` (sent as `If-None-Match`)\: `{ok: true, status: 304, notModified: true, headers}`, before any success check or body read. A 304 to any other spec is `decode`.

#### Rule 6

A 2xx in `spec.answers`\: its body is decoded with `decode(body, response.status)`, read as `answers` declares for that status\: a `Blob` for `bytes`, the parsed JSON for `json`, `undefined` for `none`, which must be empty. A `types` entry carries no parameters, and the transport compares a media type by type and subtype alone. JSON is read as UTF-8 with a fatal decoder and refused when it names a member twice or holds a number token that rounds onto an integer it does not spell (`9007199254740993`). A wrong media type or a `decode` that throws is `decode`.

#### Rule 7

A 4xx or 5xx envelope\: `http` when `spec.codes` lists its code and `refused` otherwise, keeping its status, code and envelope. An `http` result also carries the envelope's `upstream` and `detail` when the envelope has them, and never invents one it lacks.

#### Rule 8

Any other 4xx or 5xx\: `unexpected`, with its status.

#### Rule 9

Anything else, such as an undeclared 2xx or a 300\: `decode`.

#### Body reads that fail

A body read that fails after the headers, under rule 6 or 7, is `truncated`, or `cancelled` or `timeout` when the caller's signal or the timeout aborted it.

## Area `activity`

The activity log\: passes and the grabs of the last week, newest first, one page at a time.

### `GET /api/activity` activity.list

The activity log

Finished runs and the grabs of the last week, newest first, one page at a time. kind, given once per kind, keeps pass or grab rows; entry keeps one AniList id's grabs; since=mark keeps the rows after the time of the caller's mark and adds totals.

Access\: an API key with scope `view`

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `view` or `key` (HTTP bearer) with scope `view`

Parameters of activity.list

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `entry` | query | no | integer | `1` to `2147483647` | |
| `since` | query | no | [`SinceMark`](#shape-sincemark) | | |
| `kind` | query | no | array of [`ActivityFilter`](#shape-activityfilter) | `1` to `2` items; unique items; one name=value per element | |
| `cursor` | query | no | string | at most `1416` bytes | |
| `limit` | query | no | integer | `1` to `200` | |

Answers of activity.list

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`Activity`](#shape-activity) |

Errors of activity.list

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`bad_query`](#errors), [`cursor_invalid`](#errors), [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`account_mismatch`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`store_unavailable`](#errors), [`store_damaged`](#errors), [`sealing_key_unavailable`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

## Area `arr_tags`

The tag labels the arrs' last walks returned.

### `GET /api/arr-tags/all` arr\_tags.all

The arrs' tags

The union of the arrs' tag labels as each arr's last walk returned them, each label with the arrs that have it.

Access\: an API key with scope `view`

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `view` or `key` (HTTP bearer) with scope `view`

Answers of arr\_tags.all

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`ArrTags`](#shape-arrtags) |

Errors of arr\_tags.all

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`account_mismatch`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`store_unavailable`](#errors), [`store_damaged`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

## Area `auth`

Signing in and out, one's own account, and the people and API keys of the app.

### `GET /api/auth/activity` auth.activity

Answers a page of what happened on the account, and the tries to sign in that failed

Answers a page of what happened on the account, and the tries to sign in that failed.

Access\: a signed-in session, a person's own session and never an API key

Credentials\: `session` (cookie `__Host-seadex_scout_session`)

Person only\: Reachable only by a person's own session, stepped up where the row requires recent authentication, or by the owner's admin principal; by an API key only where the row takes keys and the app lets this one do it.

Adapter\: `access`

Admitted by\: `access`, which decides itself who may call this

Parameters of auth.activity

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `kind` | query | no | array of string | `0` to `128` items; one name=value per element | |
| `sort` | query | no | [`LogOrder`](#shape-logorder) | | |
| `seq_from` | query | no | integer | `1` to `9007199254740991` | |
| `seq_to` | query | no | integer | `1` to `9007199254740991` | |
| `limit` | query | no | integer | `1` to `500` | |

Answers of auth.activity

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`ActivityView`](#shape-activityview) |

Reasons of auth.activity

| Code | Reasons |
| --- | --- |
| `auth_session_expired` | `old_cookie` |
| `bad_query` | `log_kind`, `log_limit`, `log_range` |

Errors of auth.activity

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`auth_mixed_credentials`](#errors), [`bad_query`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`person_required`](#errors), [`auth_https_required`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`account_mismatch`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 503 Service Unavailable | [`accounts_unavailable`](#errors) |

### `GET /api/auth/apikeys` auth.apikeys

Lists the account's API keys, which a person needs no permission for and an API key needs api\_keys for

Lists the account's API keys, which a person needs no permission for and an API key needs api\_keys for.

Access\: an API key with scope `api_keys`

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `api_keys` or `key` (HTTP bearer) with scope `api_keys`

Adapter\: `access`

Admitted by\: `access`, which decides itself who may call this

Answers of auth.apikeys

| Status | Answer |
| --- | --- |
| 200 OK | JSON array of [`KeyView`](#shape-keyview) or null |

Reasons of auth.apikeys

| Code | Reasons |
| --- | --- |
| `auth_forbidden` | `key_not_current`, and reasons not listed here |
| `auth_session_expired` | `old_cookie` |

Errors of auth.apikeys

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`person_required`](#errors), [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`account_mismatch`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 503 Service Unavailable | [`accounts_unavailable`](#errors) |

### `POST /api/auth/apikeys` auth.apikeys.create

Creates an API key and answers its secret once

Creates an API key and answers its secret once.

Access\: an API key with scope `api_keys`, after a recent full sign-in

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `api_keys` or `key` (HTTP bearer) with scope `api_keys`

Shown once\: the answer carries a secret shown once, which no later call answers again

Adapter\: `access`

Admitted by\: `access`, which decides itself who may call this

After a lost answer\: [`x-resend`](#sending-a-write-again) no client sends it again by itself

Request body\: JSON [`NewKeyRequest`](#shape-newkeyrequest)

Parameters of auth.apikeys.create

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. The adapter access reads it where this row acts on the session or the API key of the request\: a write by a signed-in session must name its account, a key none, and another account is refused account\_mismatch. Where nobody is known yet, such as at a sign-in, it is ignored. |

Answers of auth.apikeys.create

| Status | Answer |
| --- | --- |
| 201 Created | JSON [`KeyCreatedResponse`](#shape-keycreatedresponse) |

Reasons of auth.apikeys.create

| Code | Reasons |
| --- | --- |
| `auth_forbidden` | `expiry_after_parent`, `key_not_current`, `key_retiring`, `lineage_too_deep`, `other_user`, `right_not_held`, `target_not_eligible`, and reasons not listed here |
| `auth_recent_auth_required` | `full_sign_in` |
| `auth_session_expired` | `old_cookie`, `session_gone` |
| `bad_body` | `body`, `malformed_json`, `trailing_data` |
| `invalid_body` | `body`, `expiry_invalid`, `label_disallowed_character`, `label_empty`, `label_too_long`, `no_rights`, `unknown_field` |
| `unsupported_media_type` | `content_type` |

Errors of auth.apikeys.create

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`auth_mixed_credentials`](#errors), [`bad_body`](#errors), [`invalid_body`](#errors), [`auth_unknown_right`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_recent_auth_required`](#errors), [`person_required`](#errors), [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`auth_cross_origin`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`auth_key_label_taken`](#errors), [`account_mismatch`](#errors), [`wire_mismatch`](#errors) |
| 413 Request Entity Too Large | [`body_too_large`](#errors) |
| 415 Unsupported Media Type | [`unsupported_media_type`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 503 Service Unavailable | [`accounts_unavailable`](#errors) |

### `DELETE /api/auth/apikeys/{id}` auth.apikeys.delete

Revokes one of the account's API keys, which a person needs no permission for and an API key needs api\_keys for

Revokes one of the account's API keys, which a person needs no permission for and an API key needs api\_keys for.

Access\: an API key with scope `api_keys`

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `api_keys` or `key` (HTTP bearer) with scope `api_keys`

Adapter\: `access`

Admitted by\: `access`, which decides itself who may call this

After a lost answer\: [`x-resend`](#sending-a-write-again) no client sends it again by itself

Parameters of auth.apikeys.delete

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `id` | path | yes | integer | `1` to `9007199254740991` | |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. The adapter access reads it where this row acts on the session or the API key of the request\: a write by a signed-in session must name its account, a key none, and another account is refused account\_mismatch. Where nobody is known yet, such as at a sign-in, it is ignored. |

Answers of auth.apikeys.delete

| Status | Answer |
| --- | --- |
| 204 No Content | no body |

Reasons of auth.apikeys.delete

| Code | Reasons |
| --- | --- |
| `auth_forbidden` | `key_not_current`, and reasons not listed here |
| `auth_session_expired` | `old_cookie`, `session_gone` |

Errors of auth.apikeys.delete

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`person_required`](#errors), [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`auth_cross_origin`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`account_mismatch`](#errors), [`wire_mismatch`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 503 Service Unavailable | [`accounts_unavailable`](#errors) |

### `POST /api/auth/apikeys/{id}/pause` auth.apikeys.pause

Switches one of the account's API keys off, with every key below it, until it is resumed

Switches one of the account's API keys off, with every key below it, until it is resumed.

Access\: a signed-in session, a person's own session and never an API key

Credentials\: `session` (cookie `__Host-seadex_scout_session`)

Person only\: Reachable only by a person's own session, stepped up where the row requires recent authentication, or by the owner's admin principal; by an API key only where the row takes keys and the app lets this one do it.

Adapter\: `access`

Admitted by\: `access`, which decides itself who may call this

After a lost answer\: [`x-resend`](#sending-a-write-again) no client sends it again by itself

Parameters of auth.apikeys.pause

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `id` | path | yes | integer | `1` to `9007199254740991` | |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. The adapter access reads it where this row acts on the session or the API key of the request\: a write by a signed-in session must name its account, a key none, and another account is refused account\_mismatch. Where nobody is known yet, such as at a sign-in, it is ignored. |

Answers of auth.apikeys.pause

| Status | Answer |
| --- | --- |
| 204 No Content | no body |

Reasons of auth.apikeys.pause

| Code | Reasons |
| --- | --- |
| `auth_session_expired` | `old_cookie`, `session_gone` |

Errors of auth.apikeys.pause

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`person_required`](#errors), [`auth_https_required`](#errors), [`auth_cross_origin`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`account_mismatch`](#errors), [`wire_mismatch`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 503 Service Unavailable | [`accounts_unavailable`](#errors) |

### `POST /api/auth/apikeys/{id}/rename` auth.apikeys.rename

Renames one of the account's API keys, which a person needs no permission for and an API key needs api\_keys for

Renames one of the account's API keys, which a person needs no permission for and an API key needs api\_keys for.

Access\: an API key with scope `api_keys`

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `api_keys` or `key` (HTTP bearer) with scope `api_keys`

Adapter\: `access`

Admitted by\: `access`, which decides itself who may call this

After a lost answer\: [`x-resend`](#sending-a-write-again) no client sends it again by itself

Request body\: JSON [`NameRequest`](#shape-namerequest)

Parameters of auth.apikeys.rename

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `id` | path | yes | integer | `1` to `9007199254740991` | |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. The adapter access reads it where this row acts on the session or the API key of the request\: a write by a signed-in session must name its account, a key none, and another account is refused account\_mismatch. Where nobody is known yet, such as at a sign-in, it is ignored. |

Answers of auth.apikeys.rename

| Status | Answer |
| --- | --- |
| 204 No Content | no body |

Reasons of auth.apikeys.rename

| Code | Reasons |
| --- | --- |
| `auth_forbidden` | `key_not_current`, and reasons not listed here |
| `auth_session_expired` | `old_cookie`, `session_gone` |
| `bad_body` | `body`, `malformed_json`, `trailing_data` |
| `invalid_body` | `body`, `label_disallowed_character`, `label_empty`, `label_too_long`, `unknown_field` |
| `unsupported_media_type` | `content_type` |

Errors of auth.apikeys.rename

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`auth_mixed_credentials`](#errors), [`bad_body`](#errors), [`invalid_body`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`person_required`](#errors), [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`auth_cross_origin`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`auth_key_label_taken`](#errors), [`account_mismatch`](#errors), [`wire_mismatch`](#errors) |
| 413 Request Entity Too Large | [`body_too_large`](#errors) |
| 415 Unsupported Media Type | [`unsupported_media_type`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 503 Service Unavailable | [`accounts_unavailable`](#errors) |

### `POST /api/auth/apikeys/{id}/resume` auth.apikeys.resume

Switches a paused API key on again, with the keys below it that were off for its sake

Switches a paused API key on again, with the keys below it that were off for its sake.

Access\: a signed-in session, after a recent full sign-in, a person's own session and never an API key

Credentials\: `session` (cookie `__Host-seadex_scout_session`)

Person only\: Reachable only by a person's own session, stepped up where the row requires recent authentication, or by the owner's admin principal; by an API key only where the row takes keys and the app lets this one do it.

Adapter\: `access`

Admitted by\: `access`, which decides itself who may call this

After a lost answer\: [`x-resend`](#sending-a-write-again) no client sends it again by itself

Parameters of auth.apikeys.resume

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `id` | path | yes | integer | `1` to `9007199254740991` | |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. The adapter access reads it where this row acts on the session or the API key of the request\: a write by a signed-in session must name its account, a key none, and another account is refused account\_mismatch. Where nobody is known yet, such as at a sign-in, it is ignored. |

Answers of auth.apikeys.resume

| Status | Answer |
| --- | --- |
| 204 No Content | no body |

Reasons of auth.apikeys.resume

| Code | Reasons |
| --- | --- |
| `auth_forbidden` | , and reasons not listed here |
| `auth_recent_auth_required` | `full_sign_in` |
| `auth_session_expired` | `old_cookie`, `session_gone` |

Errors of auth.apikeys.resume

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_recent_auth_required`](#errors), [`person_required`](#errors), [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`auth_cross_origin`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`account_mismatch`](#errors), [`wire_mismatch`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 503 Service Unavailable | [`accounts_unavailable`](#errors) |

### `POST /api/auth/apikeys/{id}/rights` auth.apikeys.rights

Changes what one of the account's API keys may do, without a new secret

Changes what one of the account's API keys may do, without a new secret.

Access\: a signed-in session, after a recent full sign-in, a person's own session and never an API key

Credentials\: `session` (cookie `__Host-seadex_scout_session`)

Person only\: Reachable only by a person's own session, stepped up where the row requires recent authentication, or by the owner's admin principal; by an API key only where the row takes keys and the app lets this one do it.

Adapter\: `access`

Admitted by\: `access`, which decides itself who may call this

After a lost answer\: [`x-resend`](#sending-a-write-again) no client sends it again by itself

Request body\: JSON [`KeyRightsRequest`](#shape-keyrightsrequest)

Parameters of auth.apikeys.rights

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `id` | path | yes | integer | `1` to `9007199254740991` | |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. The adapter access reads it where this row acts on the session or the API key of the request\: a write by a signed-in session must name its account, a key none, and another account is refused account\_mismatch. Where nobody is known yet, such as at a sign-in, it is ignored. |

Answers of auth.apikeys.rights

| Status | Answer |
| --- | --- |
| 204 No Content | no body |

Reasons of auth.apikeys.rights

| Code | Reasons |
| --- | --- |
| `auth_forbidden` | `right_not_held`, and reasons not listed here |
| `auth_recent_auth_required` | `full_sign_in` |
| `auth_session_expired` | `old_cookie`, `session_gone` |
| `bad_body` | `body`, `malformed_json`, `trailing_data` |
| `invalid_body` | `body`, `no_rights`, `unknown_field` |
| `unsupported_media_type` | `content_type` |

Errors of auth.apikeys.rights

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`auth_mixed_credentials`](#errors), [`bad_body`](#errors), [`invalid_body`](#errors), [`auth_unknown_right`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_recent_auth_required`](#errors), [`person_required`](#errors), [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`auth_cross_origin`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`account_mismatch`](#errors), [`wire_mismatch`](#errors) |
| 413 Request Entity Too Large | [`body_too_large`](#errors) |
| 415 Unsupported Media Type | [`unsupported_media_type`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 503 Service Unavailable | [`accounts_unavailable`](#errors) |

### `POST /api/auth/apikeys/{id}/rotate` auth.apikeys.rotate

Replaces an API key's secret and answers the new one once

Replaces an API key's secret and answers the new one once.

Access\: a signed-in session, after a recent full sign-in, a person's own session and never an API key

Credentials\: `session` (cookie `__Host-seadex_scout_session`)

Person only\: Reachable only by a person's own session, stepped up where the row requires recent authentication, or by the owner's admin principal; by an API key only where the row takes keys and the app lets this one do it.

Shown once\: the answer carries a secret shown once, which no later call answers again

Adapter\: `access`

Admitted by\: `access`, which decides itself who may call this

After a lost answer\: [`x-resend`](#sending-a-write-again) no client sends it again by itself

Parameters of auth.apikeys.rotate

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `id` | path | yes | integer | `1` to `9007199254740991` | |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. The adapter access reads it where this row acts on the session or the API key of the request\: a write by a signed-in session must name its account, a key none, and another account is refused account\_mismatch. Where nobody is known yet, such as at a sign-in, it is ignored. |

Answers of auth.apikeys.rotate

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`KeyCreatedResponse`](#shape-keycreatedresponse) |

Reasons of auth.apikeys.rotate

| Code | Reasons |
| --- | --- |
| `auth_forbidden` | `key_expired`, and reasons not listed here |
| `auth_recent_auth_required` | `full_sign_in` |
| `auth_session_expired` | `old_cookie`, `session_gone` |

Errors of auth.apikeys.rotate

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_recent_auth_required`](#errors), [`person_required`](#errors), [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`auth_cross_origin`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`account_mismatch`](#errors), [`wire_mismatch`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 503 Service Unavailable | [`accounts_unavailable`](#errors) |

### `GET /api/auth/apikeys/self` auth.apikeys.self

Answers the API key the request came with\: what it may do and when it ends

Answers the API key the request came with\: what it may do and when it ends.

Access\: an API key

Credentials\: `key` (HTTP bearer)

Adapter\: `access`

Admitted by\: `access`, which decides itself who may call this

Answers of auth.apikeys.self

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`KeyView`](#shape-keyview) |

Reasons of auth.apikeys.self

| Code | Reasons |
| --- | --- |
| `auth_session_expired` | `old_cookie` |

Errors of auth.apikeys.self

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_key_required`](#errors), [`auth_https_required`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`account_mismatch`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 503 Service Unavailable | [`accounts_unavailable`](#errors) |

### `GET /api/auth/browsers` auth.browsers

Lists the browsers the account knows, since the person has signed in on them

Lists the browsers the account knows, since the person has signed in on them.

Access\: a signed-in session, a person's own session and never an API key

Credentials\: `session` (cookie `__Host-seadex_scout_session`)

Person only\: Reachable only by a person's own session, stepped up where the row requires recent authentication, or by the owner's admin principal; by an API key only where the row takes keys and the app lets this one do it.

Adapter\: `access`

Admitted by\: `access`, which decides itself who may call this

Answers of auth.browsers

| Status | Answer |
| --- | --- |
| 200 OK | JSON array of [`BrowserView`](#shape-browserview) or null |

Reasons of auth.browsers

| Code | Reasons |
| --- | --- |
| `auth_session_expired` | `old_cookie` |

Errors of auth.browsers

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`person_required`](#errors), [`auth_https_required`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`account_mismatch`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 503 Service Unavailable | [`accounts_unavailable`](#errors) |

### `DELETE /api/auth/browsers/{id}` auth.browsers.delete

Forgets one of the account's browsers and ends its sessions

Forgets one of the account's browsers and ends its sessions.

Access\: a signed-in session, a person's own session and never an API key

Credentials\: `session` (cookie `__Host-seadex_scout_session`)

Person only\: Reachable only by a person's own session, stepped up where the row requires recent authentication, or by the owner's admin principal; by an API key only where the row takes keys and the app lets this one do it.

Adapter\: `access`

Admitted by\: `access`, which decides itself who may call this

After a lost answer\: [`x-resend`](#sending-a-write-again) no client sends it again by itself

Parameters of auth.browsers.delete

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `id` | path | yes | string | exactly `32` bytes | |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. The adapter access reads it where this row acts on the session or the API key of the request\: a write by a signed-in session must name its account, a key none, and another account is refused account\_mismatch. Where nobody is known yet, such as at a sign-in, it is ignored. |

Answers of auth.browsers.delete

| Status | Answer |
| --- | --- |
| 204 No Content | no body |

Reasons of auth.browsers.delete

| Code | Reasons |
| --- | --- |
| `auth_session_expired` | `old_cookie`, `session_gone` |

Errors of auth.browsers.delete

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`person_required`](#errors), [`auth_https_required`](#errors), [`auth_cross_origin`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`account_mismatch`](#errors), [`wire_mismatch`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 503 Service Unavailable | [`accounts_unavailable`](#errors) |

### `POST /api/auth/browsers/forget-others` auth.browsers.forget\_others

Ends every session of the account but the current one, and forgets every browser but its own

Ends every session of the account but the current one, and forgets every browser but its own.

Access\: a signed-in session, after a recent step-up, a person's own session and never an API key

Credentials\: `session` (cookie `__Host-seadex_scout_session`)

Person only\: Reachable only by a person's own session, stepped up where the row requires recent authentication, or by the owner's admin principal; by an API key only where the row takes keys and the app lets this one do it.

Adapter\: `access`

Admitted by\: `access`, which decides itself who may call this

After a lost answer\: [`x-resend`](#sending-a-write-again) no client sends it again by itself

Parameters of auth.browsers.forget\_others

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. The adapter access reads it where this row acts on the session or the API key of the request\: a write by a signed-in session must name its account, a key none, and another account is refused account\_mismatch. Where nobody is known yet, such as at a sign-in, it is ignored. |

Answers of auth.browsers.forget\_others

| Status | Answer |
| --- | --- |
| 204 No Content | no body |

Reasons of auth.browsers.forget\_others

| Code | Reasons |
| --- | --- |
| `auth_session_expired` | `old_cookie`, `session_gone` |

Errors of auth.browsers.forget\_others

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_recent_auth_required`](#errors), [`person_required`](#errors), [`auth_https_required`](#errors), [`auth_cross_origin`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`account_mismatch`](#errors), [`wire_mismatch`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 503 Service Unavailable | [`accounts_unavailable`](#errors) |

### `POST /api/auth/login/code` auth.login.code

Completes a pending sign-in with an authenticator app code or, after a temporary password, answers the step that sets a new credential

Completes a pending sign-in with an authenticator app code or, after a temporary password, answers the step that sets a new credential.

Access\: public\: no credential

Shown once\: the answer carries a secret shown once, which no later call answers again

Adapter\: `access`

Admitted by\: `access`, which decides itself who may call this

After a lost answer\: [`x-resend`](#sending-a-write-again) no client sends it again by itself

Request body\: JSON [`CodeRequest`](#shape-coderequest)

Parameters of auth.login.code

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `X-Auth-Trusted-Device` | header | no | boolean | | |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. The adapter access reads it where this row acts on the session or the API key of the request\: a write by a signed-in session must name its account, a key none, and another account is refused account\_mismatch. Where nobody is known yet, such as at a sign-in, it is ignored. |

Answers of auth.login.code

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`SignInOutcome`](#shape-signinoutcome) |

Reasons of auth.login.code

| Code | Reasons |
| --- | --- |
| `auth_code_invalid` | `code_invalid`, `code_reused`, `method_locked` |
| `bad_body` | `body`, `malformed_json`, `trailing_data` |
| `invalid_body` | `body`, `unknown_field` |
| `unsupported_media_type` | `content_type` |

Errors of auth.login.code

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`auth_mixed_credentials`](#errors), [`bad_body`](#errors), [`invalid_body`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_code_invalid`](#errors), [`auth_token_invalid`](#errors) |
| 403 Forbidden | [`auth_https_required`](#errors), [`auth_totp_disabled`](#errors), [`auth_cross_origin`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`wire_mismatch`](#errors) |
| 413 Request Entity Too Large | [`body_too_large`](#errors) |
| 415 Unsupported Media Type | [`unsupported_media_type`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 503 Service Unavailable | [`accounts_unavailable`](#errors), [`auth_second_factor_unavailable`](#errors) |

### `POST /api/auth/login/passkey/begin` auth.login.passkey.begin

Starts a passkey sign-in, unless the request's Origin header names another page

Starts a passkey sign-in, unless the request's Origin header names another page.

Access\: public\: no credential

Adapter\: `access`

Admitted by\: `access`, which decides itself who may call this

After a lost answer\: [`x-resend`](#sending-a-write-again) no client sends it again by itself

Parameters of auth.login.passkey.begin

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. The adapter access reads it where this row acts on the session or the API key of the request\: a write by a signed-in session must name its account, a key none, and another account is refused account\_mismatch. Where nobody is known yet, such as at a sign-in, it is ignored. |

Answers of auth.login.passkey.begin

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`CeremonyResponse`](#shape-ceremonyresponse) |

Reasons of auth.login.passkey.begin

| Code | Reasons |
| --- | --- |
| `auth_origin_refused` | `host_not_covered`, `insecure_scheme`, `ip_host`, `no_origin`, `not_allowlisted` |

Errors of auth.login.passkey.begin

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`auth_mixed_credentials`](#errors), [`auth_passkeys_unavailable`](#errors), [`auth_origin_refused`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 403 Forbidden | [`auth_https_required`](#errors), [`auth_cross_origin`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`wire_mismatch`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 503 Service Unavailable | [`accounts_unavailable`](#errors) |

### `POST /api/auth/login/passkey/finish` auth.login.passkey.finish

Finishes a passkey sign-in and answers the session

Finishes a passkey sign-in and answers the session.

Access\: public\: no credential

Adapter\: `access`

Admitted by\: `access`, which decides itself who may call this

After a lost answer\: [`x-resend`](#sending-a-write-again) no client sends it again by itself

Request body\: JSON [`AuthenticationResponseJSON`](#shape-authenticationresponsejson)

Parameters of auth.login.passkey.finish

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `X-Auth-Ceremony` | header | yes | string | `1` to `4096` bytes; pattern `"^[\\x20-\\x7E]*$"` | |
| `X-Auth-Trusted-Device` | header | no | boolean | | |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. The adapter access reads it where this row acts on the session or the API key of the request\: a write by a signed-in session must name its account, a key none, and another account is refused account\_mismatch. Where nobody is known yet, such as at a sign-in, it is ignored. |

Answers of auth.login.passkey.finish

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`PasskeySignedInResponse`](#shape-passkeysignedinresponse) |

Reasons of auth.login.passkey.finish

| Code | Reasons |
| --- | --- |
| `bad_body` | `body`, `malformed_json`, `trailing_data` |
| `invalid_body` | `body` |
| `unsupported_media_type` | `content_type` |

Errors of auth.login.passkey.finish

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`auth_mixed_credentials`](#errors), [`bad_body`](#errors), [`invalid_body`](#errors), [`auth_passkeys_unavailable`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_invalid_credentials`](#errors), [`auth_ceremony_invalid`](#errors), [`auth_unknown_credential`](#errors), [`auth_assertion_failed`](#errors) |
| 403 Forbidden | [`auth_https_required`](#errors), [`auth_cross_origin`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`wire_mismatch`](#errors) |
| 413 Request Entity Too Large | [`body_too_large`](#errors) |
| 415 Unsupported Media Type | [`unsupported_media_type`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 503 Service Unavailable | [`accounts_unavailable`](#errors) |

### `POST /api/auth/login/password` auth.login.password

Signs in with a password and answers a session or a pending sign-in

Signs in with a password and answers a session or a pending sign-in.

Access\: public\: no credential

Shown once\: the answer carries a secret shown once, which no later call answers again

Adapter\: `access`

Admitted by\: `access`, which decides itself who may call this

After a lost answer\: [`x-resend`](#sending-a-write-again) no client sends it again by itself

Request body\: JSON [`LoginRequest`](#shape-loginrequest)

Parameters of auth.login.password

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `X-Auth-Trusted-Device` | header | no | boolean | | |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. The adapter access reads it where this row acts on the session or the API key of the request\: a write by a signed-in session must name its account, a key none, and another account is refused account\_mismatch. Where nobody is known yet, such as at a sign-in, it is ignored. |

Answers of auth.login.password

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`SignInOutcome`](#shape-signinoutcome) |

Reasons of auth.login.password

| Code | Reasons |
| --- | --- |
| `auth_forbidden` | `no_usable_method` |
| `auth_second_factor_required` | `enrol_needs_known_device` |
| `auth_username_invalid` | `disallowed_character`, `empty`, `too_long` |
| `bad_body` | `body`, `malformed_json`, `trailing_data` |
| `invalid_body` | `body`, `unknown_field` |
| `unsupported_media_type` | `content_type` |

Errors of auth.login.password

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`auth_mixed_credentials`](#errors), [`bad_body`](#errors), [`invalid_body`](#errors), [`auth_username_invalid`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_invalid_credentials`](#errors) |
| 403 Forbidden | [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`auth_second_factor_required`](#errors), [`auth_cross_origin`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`wire_mismatch`](#errors) |
| 413 Request Entity Too Large | [`body_too_large`](#errors) |
| 415 Unsupported Media Type | [`unsupported_media_type`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 503 Service Unavailable | [`auth_busy`](#errors), [`accounts_unavailable`](#errors) |

### `POST /api/auth/login/recovery-code` auth.login.recovery\_code

Checks a recovery code on a pending sign-in and answers the next step\: enrolling a new second factor or, after a temporary password, setting a new credential

Checks a recovery code on a pending sign-in and answers the next step\: enrolling a new second factor or, after a temporary password, setting a new credential.

Access\: public\: no credential

Shown once\: the answer carries a secret shown once, which no later call answers again

Adapter\: `access`

Admitted by\: `access`, which decides itself who may call this

After a lost answer\: [`x-resend`](#sending-a-write-again) no client sends it again by itself

Request body\: JSON [`CodeRequest`](#shape-coderequest)

Parameters of auth.login.recovery\_code

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. The adapter access reads it where this row acts on the session or the API key of the request\: a write by a signed-in session must name its account, a key none, and another account is refused account\_mismatch. Where nobody is known yet, such as at a sign-in, it is ignored. |

Answers of auth.login.recovery\_code

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`SignInOutcome`](#shape-signinoutcome) |

Reasons of auth.login.recovery\_code

| Code | Reasons |
| --- | --- |
| `auth_code_invalid` | `code_invalid`, `method_locked` |
| `auth_forbidden` | `no_usable_method` |
| `bad_body` | `body`, `malformed_json`, `trailing_data` |
| `invalid_body` | `body`, `unknown_field` |
| `unsupported_media_type` | `content_type` |

Errors of auth.login.recovery\_code

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`auth_mixed_credentials`](#errors), [`bad_body`](#errors), [`invalid_body`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_code_invalid`](#errors), [`auth_token_invalid`](#errors) |
| 403 Forbidden | [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`auth_cross_origin`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`wire_mismatch`](#errors) |
| 413 Request Entity Too Large | [`body_too_large`](#errors) |
| 415 Unsupported Media Type | [`unsupported_media_type`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 503 Service Unavailable | [`auth_busy`](#errors), [`accounts_unavailable`](#errors) |

### `POST /api/auth/login/second-passkey/begin` auth.login.second\_passkey.begin

Starts the passkey assertion that completes a pending sign-in, unless the request's Origin header names another page

Starts the passkey assertion that completes a pending sign-in, unless the request's Origin header names another page.

Access\: public\: no credential

Adapter\: `access`

Admitted by\: `access`, which decides itself who may call this

After a lost answer\: [`x-resend`](#sending-a-write-again) no client sends it again by itself

Request body\: JSON [`TicketRequest`](#shape-ticketrequest)

Parameters of auth.login.second\_passkey.begin

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. The adapter access reads it where this row acts on the session or the API key of the request\: a write by a signed-in session must name its account, a key none, and another account is refused account\_mismatch. Where nobody is known yet, such as at a sign-in, it is ignored. |

Answers of auth.login.second\_passkey.begin

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`CeremonyResponse`](#shape-ceremonyresponse) |

Reasons of auth.login.second\_passkey.begin

| Code | Reasons |
| --- | --- |
| `auth_origin_refused` | `host_not_covered`, `insecure_scheme`, `ip_host`, `no_origin`, `not_allowlisted` |
| `bad_body` | `body`, `malformed_json`, `trailing_data` |
| `invalid_body` | `body`, `unknown_field` |
| `unsupported_media_type` | `content_type` |

Errors of auth.login.second\_passkey.begin

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`auth_mixed_credentials`](#errors), [`bad_body`](#errors), [`invalid_body`](#errors), [`auth_passkeys_unavailable`](#errors), [`auth_origin_refused`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_token_invalid`](#errors) |
| 403 Forbidden | [`auth_https_required`](#errors), [`auth_cross_origin`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`wire_mismatch`](#errors) |
| 413 Request Entity Too Large | [`body_too_large`](#errors) |
| 415 Unsupported Media Type | [`unsupported_media_type`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 503 Service Unavailable | [`accounts_unavailable`](#errors) |

### `POST /api/auth/login/second-passkey/finish` auth.login.second\_passkey.finish

Finishes the passkey assertion that completes a pending sign-in or, after a temporary password, answers the step that sets a new credential

Finishes the passkey assertion that completes a pending sign-in or, after a temporary password, answers the step that sets a new credential.

Access\: public\: no credential

Adapter\: `access`

Admitted by\: `access`, which decides itself who may call this

After a lost answer\: [`x-resend`](#sending-a-write-again) no client sends it again by itself

Request body\: JSON [`AuthenticationResponseJSON`](#shape-authenticationresponsejson)

Parameters of auth.login.second\_passkey.finish

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `X-Auth-Ceremony` | header | yes | string | `1` to `4096` bytes; pattern `"^[\\x20-\\x7E]*$"` | |
| `X-Auth-Trusted-Device` | header | no | boolean | | |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. The adapter access reads it where this row acts on the session or the API key of the request\: a write by a signed-in session must name its account, a key none, and another account is refused account\_mismatch. Where nobody is known yet, such as at a sign-in, it is ignored. |

Answers of auth.login.second\_passkey.finish

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`PasskeyStepOutcome`](#shape-passkeystepoutcome) |

Reasons of auth.login.second\_passkey.finish

| Code | Reasons |
| --- | --- |
| `auth_forbidden` | `no_usable_method` |
| `bad_body` | `body`, `malformed_json`, `trailing_data` |
| `invalid_body` | `body` |
| `unsupported_media_type` | `content_type` |

Errors of auth.login.second\_passkey.finish

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`auth_mixed_credentials`](#errors), [`bad_body`](#errors), [`invalid_body`](#errors), [`auth_passkeys_unavailable`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_token_invalid`](#errors), [`auth_ceremony_invalid`](#errors), [`auth_unknown_credential`](#errors), [`auth_assertion_failed`](#errors) |
| 403 Forbidden | [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`auth_cross_origin`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`wire_mismatch`](#errors) |
| 413 Request Entity Too Large | [`body_too_large`](#errors) |
| 415 Unsupported Media Type | [`unsupported_media_type`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 503 Service Unavailable | [`accounts_unavailable`](#errors) |

### `POST /api/auth/login/set-passkey/begin` auth.login.set\_passkey.begin

Starts the passkey registration that replaces a temporary password, unless the request's Origin header names another page

Starts the passkey registration that replaces a temporary password, unless the request's Origin header names another page.

Access\: public\: no credential

Adapter\: `access`

Admitted by\: `access`, which decides itself who may call this

After a lost answer\: [`x-resend`](#sending-a-write-again) no client sends it again by itself

Request body\: JSON [`TicketRequest`](#shape-ticketrequest)

Parameters of auth.login.set\_passkey.begin

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. The adapter access reads it where this row acts on the session or the API key of the request\: a write by a signed-in session must name its account, a key none, and another account is refused account\_mismatch. Where nobody is known yet, such as at a sign-in, it is ignored. |

Answers of auth.login.set\_passkey.begin

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`CeremonyResponse`](#shape-ceremonyresponse) |

Reasons of auth.login.set\_passkey.begin

| Code | Reasons |
| --- | --- |
| `auth_origin_refused` | `host_not_covered`, `insecure_scheme`, `ip_host`, `no_origin`, `not_allowlisted` |
| `bad_body` | `body`, `malformed_json`, `trailing_data` |
| `invalid_body` | `body`, `unknown_field` |
| `unsupported_media_type` | `content_type` |

Errors of auth.login.set\_passkey.begin

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`auth_mixed_credentials`](#errors), [`bad_body`](#errors), [`invalid_body`](#errors), [`auth_passkeys_unavailable`](#errors), [`auth_origin_refused`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_token_invalid`](#errors) |
| 403 Forbidden | [`auth_https_required`](#errors), [`auth_cross_origin`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`wire_mismatch`](#errors) |
| 413 Request Entity Too Large | [`body_too_large`](#errors) |
| 415 Unsupported Media Type | [`unsupported_media_type`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 503 Service Unavailable | [`accounts_unavailable`](#errors) |

### `POST /api/auth/login/set-passkey/finish` auth.login.set\_passkey.finish

Finishes the passkey registration that replaces a temporary password and answers the credential set, with no session

Finishes the passkey registration that replaces a temporary password and answers the credential set, with no session.

Access\: public\: no credential

Shown once\: the answer carries a secret shown once, which no later call answers again

Adapter\: `access`

Admitted by\: `access`, which decides itself who may call this

After a lost answer\: [`x-resend`](#sending-a-write-again) no client sends it again by itself

Request body\: JSON [`RegistrationResponseJSON`](#shape-registrationresponsejson)

Parameters of auth.login.set\_passkey.finish

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `X-Auth-Ceremony` | header | yes | string | `1` to `4096` bytes; pattern `"^[\\x20-\\x7E]*$"` | |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. The adapter access reads it where this row acts on the session or the API key of the request\: a write by a signed-in session must name its account, a key none, and another account is refused account\_mismatch. Where nobody is known yet, such as at a sign-in, it is ignored. |

Answers of auth.login.set\_passkey.finish

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`SignInOutcome`](#shape-signinoutcome) |

Reasons of auth.login.set\_passkey.finish

| Code | Reasons |
| --- | --- |
| `bad_body` | `body`, `malformed_json`, `trailing_data` |
| `invalid_body` | `body` |
| `unsupported_media_type` | `content_type` |

Errors of auth.login.set\_passkey.finish

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`auth_mixed_credentials`](#errors), [`bad_body`](#errors), [`invalid_body`](#errors), [`auth_passkeys_unavailable`](#errors), [`auth_not_discoverable`](#errors), [`auth_registration_failed`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_token_invalid`](#errors), [`auth_ceremony_invalid`](#errors) |
| 403 Forbidden | [`auth_https_required`](#errors), [`auth_cross_origin`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`auth_duplicate_credential`](#errors), [`wire_mismatch`](#errors) |
| 413 Request Entity Too Large | [`body_too_large`](#errors) |
| 415 Unsupported Media Type | [`unsupported_media_type`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 503 Service Unavailable | [`accounts_unavailable`](#errors) |

### `POST /api/auth/login/set-password` auth.login.set\_password

Sets the password chosen after a temporary password and answers the credential set, with no session, or a pending sign-in

Sets the password chosen after a temporary password and answers the credential set, with no session, or a pending sign-in.

Access\: public\: no credential

Shown once\: the answer carries a secret shown once, which no later call answers again

Adapter\: `access`

Admitted by\: `access`, which decides itself who may call this

After a lost answer\: [`x-resend`](#sending-a-write-again) no client sends it again by itself

Request body\: JSON [`SetPasswordRequest`](#shape-setpasswordrequest)

Parameters of auth.login.set\_password

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. The adapter access reads it where this row acts on the session or the API key of the request\: a write by a signed-in session must name its account, a key none, and another account is refused account\_mismatch. Where nobody is known yet, such as at a sign-in, it is ignored. |

Answers of auth.login.set\_password

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`SignInOutcome`](#shape-signinoutcome) |

Reasons of auth.login.set\_password

| Code | Reasons |
| --- | --- |
| `auth_forbidden` | `no_usable_method` |
| `auth_password_rejected` | `breached`, `common`, `contains_forbidden_word`, `contains_username`, `is_temporary_password`, `too_long`, `too_short` |
| `bad_body` | `body`, `malformed_json`, `trailing_data` |
| `invalid_body` | `body`, `unknown_field` |
| `unsupported_media_type` | `content_type` |

Errors of auth.login.set\_password

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`auth_mixed_credentials`](#errors), [`bad_body`](#errors), [`invalid_body`](#errors), [`auth_password_rejected`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_token_invalid`](#errors) |
| 403 Forbidden | [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`auth_password_owner_only`](#errors), [`auth_cross_origin`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`wire_mismatch`](#errors) |
| 413 Request Entity Too Large | [`body_too_large`](#errors) |
| 415 Unsupported Media Type | [`unsupported_media_type`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 503 Service Unavailable | [`auth_busy`](#errors), [`accounts_unavailable`](#errors), [`auth_breach_check_unavailable`](#errors) |

### `POST /api/auth/logout` auth.logout

Ends the presented session and clears its cookie

Ends the presented session and clears its cookie.

Access\: public\: no credential

Adapter\: `access`

Admitted by\: `access`, which decides itself who may call this

After a lost answer\: [`x-resend`](#sending-a-write-again) no client sends it again by itself

Parameters of auth.logout

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. The adapter access reads it where this row acts on the session or the API key of the request\: a write by a signed-in session must name its account, a key none, and another account is refused account\_mismatch. Where nobody is known yet, such as at a sign-in, it is ignored. |

Answers of auth.logout

| Status | Answer |
| --- | --- |
| 204 No Content | no body |

Errors of auth.logout

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 403 Forbidden | [`auth_https_required`](#errors), [`auth_cross_origin`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`account_mismatch`](#errors), [`wire_mismatch`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 503 Service Unavailable | [`accounts_unavailable`](#errors) |

### `GET /api/auth/me` auth.me

Answers the signed-in account, its session and its sign-in methods

Answers the signed-in account, its session and its sign-in methods.

Access\: a signed-in session, a person's own session and never an API key, not counted as session activity

Credentials\: `session` (cookie `__Host-seadex_scout_session`)

Person only\: Reachable only by a person's own session, stepped up where the row requires recent authentication, or by the owner's admin principal; by an API key only where the row takes keys and the app lets this one do it.

Adapter\: `access`

Admitted by\: `access`, which decides itself who may call this

Answers of auth.me

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`MeResponse`](#shape-meresponse) |

Reasons of auth.me

| Code | Reasons |
| --- | --- |
| `auth_session_expired` | `old_cookie`, `session_gone` |

Errors of auth.me

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`person_required`](#errors), [`auth_https_required`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`account_mismatch`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 503 Service Unavailable | [`accounts_unavailable`](#errors) |

### `GET /api/auth/passkeys` auth.passkeys

Lists the account's passkeys

Lists the account's passkeys.

Access\: a signed-in session, a person's own session and never an API key

Credentials\: `session` (cookie `__Host-seadex_scout_session`)

Person only\: Reachable only by a person's own session, stepped up where the row requires recent authentication, or by the owner's admin principal; by an API key only where the row takes keys and the app lets this one do it.

Adapter\: `access`

Admitted by\: `access`, which decides itself who may call this

Answers of auth.passkeys

| Status | Answer |
| --- | --- |
| 200 OK | JSON array of [`PasskeyView`](#shape-passkeyview) or null |

Reasons of auth.passkeys

| Code | Reasons |
| --- | --- |
| `auth_session_expired` | `old_cookie`, `session_gone` |

Errors of auth.passkeys

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`person_required`](#errors), [`auth_https_required`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`account_mismatch`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 503 Service Unavailable | [`accounts_unavailable`](#errors) |

### `POST /api/auth/passkeys/begin` auth.passkeys.begin

Starts registering a new passkey on the account, unless the request's Origin header names another page

Starts registering a new passkey on the account, unless the request's Origin header names another page.

Access\: a signed-in session, after a recent step-up, a person's own session and never an API key

Credentials\: `session` (cookie `__Host-seadex_scout_session`)

Person only\: Reachable only by a person's own session, stepped up where the row requires recent authentication, or by the owner's admin principal; by an API key only where the row takes keys and the app lets this one do it.

Adapter\: `access`

Admitted by\: `access`, which decides itself who may call this

After a lost answer\: [`x-resend`](#sending-a-write-again) no client sends it again by itself

Request body\: JSON [`SecondFactorProof`](#shape-secondfactorproof)

Parameters of auth.passkeys.begin

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. The adapter access reads it where this row acts on the session or the API key of the request\: a write by a signed-in session must name its account, a key none, and another account is refused account\_mismatch. Where nobody is known yet, such as at a sign-in, it is ignored. |

Answers of auth.passkeys.begin

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`CeremonyResponse`](#shape-ceremonyresponse) |

Reasons of auth.passkeys.begin

| Code | Reasons |
| --- | --- |
| `auth_code_invalid` | `code_invalid`, `code_reused`, `method_locked` |
| `auth_origin_refused` | `host_not_covered`, `insecure_scheme`, `ip_host`, `no_origin`, `not_allowlisted` |
| `auth_session_expired` | `old_cookie`, `session_gone` |
| `bad_body` | `body`, `malformed_json`, `trailing_data` |
| `invalid_body` | `body`, `second_factor_proof_required`, `unknown_field` |
| `unsupported_media_type` | `content_type` |

Errors of auth.passkeys.begin

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`auth_mixed_credentials`](#errors), [`bad_body`](#errors), [`invalid_body`](#errors), [`auth_passkeys_unavailable`](#errors), [`auth_origin_refused`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors), [`auth_code_invalid`](#errors), [`auth_ceremony_invalid`](#errors), [`auth_unknown_credential`](#errors), [`auth_assertion_failed`](#errors) |
| 403 Forbidden | [`auth_recent_auth_required`](#errors), [`person_required`](#errors), [`auth_https_required`](#errors), [`auth_totp_disabled`](#errors), [`auth_cross_origin`](#errors), [`auth_sso_only`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`account_mismatch`](#errors), [`wire_mismatch`](#errors) |
| 413 Request Entity Too Large | [`body_too_large`](#errors) |
| 415 Unsupported Media Type | [`unsupported_media_type`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 503 Service Unavailable | [`accounts_unavailable`](#errors), [`auth_second_factor_unavailable`](#errors) |

### `POST /api/auth/passkeys/finish` auth.passkeys.finish

Finishes registering a passkey and answers it with any new recovery code

Finishes registering a passkey and answers it with any new recovery code.

Access\: a signed-in session, after a recent step-up, a person's own session and never an API key

Credentials\: `session` (cookie `__Host-seadex_scout_session`)

Person only\: Reachable only by a person's own session, stepped up where the row requires recent authentication, or by the owner's admin principal; by an API key only where the row takes keys and the app lets this one do it.

Shown once\: the answer carries a secret shown once, which no later call answers again

Adapter\: `access`

Admitted by\: `access`, which decides itself who may call this

After a lost answer\: [`x-resend`](#sending-a-write-again) no client sends it again by itself

Request body\: JSON [`RegistrationResponseJSON`](#shape-registrationresponsejson)

Parameters of auth.passkeys.finish

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `X-Auth-Ceremony` | header | yes | string | `1` to `4096` bytes; pattern `"^[\\x20-\\x7E]*$"` | |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. The adapter access reads it where this row acts on the session or the API key of the request\: a write by a signed-in session must name its account, a key none, and another account is refused account\_mismatch. Where nobody is known yet, such as at a sign-in, it is ignored. |

Answers of auth.passkeys.finish

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`PasskeyRegisteredResponse`](#shape-passkeyregisteredresponse) |

Reasons of auth.passkeys.finish

| Code | Reasons |
| --- | --- |
| `auth_session_expired` | `old_cookie`, `session_gone` |
| `bad_body` | `body`, `malformed_json`, `trailing_data` |
| `invalid_body` | `body`, `second_factor_proof_required` |
| `unsupported_media_type` | `content_type` |

Errors of auth.passkeys.finish

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`auth_mixed_credentials`](#errors), [`bad_body`](#errors), [`invalid_body`](#errors), [`auth_passkeys_unavailable`](#errors), [`auth_not_discoverable`](#errors), [`auth_registration_failed`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors), [`auth_ceremony_invalid`](#errors) |
| 403 Forbidden | [`auth_recent_auth_required`](#errors), [`person_required`](#errors), [`auth_https_required`](#errors), [`auth_cross_origin`](#errors), [`auth_sso_only`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`auth_duplicate_credential`](#errors), [`account_mismatch`](#errors), [`wire_mismatch`](#errors) |
| 413 Request Entity Too Large | [`body_too_large`](#errors) |
| 415 Unsupported Media Type | [`unsupported_media_type`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 503 Service Unavailable | [`auth_busy`](#errors), [`accounts_unavailable`](#errors) |

### `POST /api/auth/passkeys/{id}/remove` auth.passkeys.remove

Removes one of the account's passkeys

Removes one of the account's passkeys.

Access\: a signed-in session, after a recent step-up, a person's own session and never an API key

Credentials\: `session` (cookie `__Host-seadex_scout_session`)

Person only\: Reachable only by a person's own session, stepped up where the row requires recent authentication, or by the owner's admin principal; by an API key only where the row takes keys and the app lets this one do it.

Adapter\: `access`

Admitted by\: `access`, which decides itself who may call this

After a lost answer\: [`x-resend`](#sending-a-write-again) no client sends it again by itself

Request body\: JSON [`FactorRemovalRequest`](#shape-factorremovalrequest)

Parameters of auth.passkeys.remove

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `id` | path | yes | integer | `1` to `9007199254740991` | |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. The adapter access reads it where this row acts on the session or the API key of the request\: a write by a signed-in session must name its account, a key none, and another account is refused account\_mismatch. Where nobody is known yet, such as at a sign-in, it is ignored. |

Answers of auth.passkeys.remove

| Status | Answer |
| --- | --- |
| 204 No Content | no body |

Reasons of auth.passkeys.remove

| Code | Reasons |
| --- | --- |
| `auth_code_invalid` | `code_invalid`, `code_reused`, `method_locked` |
| `auth_last_method` | `last_second_factor` |
| `auth_session_expired` | `old_cookie`, `session_gone` |
| `bad_body` | `body`, `malformed_json`, `trailing_data` |
| `invalid_body` | `body`, `second_factor_proof_required`, `unknown_field` |
| `unsupported_media_type` | `content_type` |

Errors of auth.passkeys.remove

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`auth_mixed_credentials`](#errors), [`bad_body`](#errors), [`invalid_body`](#errors), [`auth_passkeys_unavailable`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors), [`auth_code_invalid`](#errors), [`auth_ceremony_invalid`](#errors), [`auth_unknown_credential`](#errors), [`auth_assertion_failed`](#errors) |
| 403 Forbidden | [`auth_recent_auth_required`](#errors), [`person_required`](#errors), [`auth_https_required`](#errors), [`auth_totp_disabled`](#errors), [`auth_cross_origin`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`auth_last_method`](#errors), [`account_mismatch`](#errors), [`wire_mismatch`](#errors) |
| 413 Request Entity Too Large | [`body_too_large`](#errors) |
| 415 Unsupported Media Type | [`unsupported_media_type`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 503 Service Unavailable | [`accounts_unavailable`](#errors), [`auth_second_factor_unavailable`](#errors) |

### `POST /api/auth/passkeys/{id}/rename` auth.passkeys.rename

Renames one of the account's passkeys

Renames one of the account's passkeys.

Access\: a signed-in session, a person's own session and never an API key

Credentials\: `session` (cookie `__Host-seadex_scout_session`)

Person only\: Reachable only by a person's own session, stepped up where the row requires recent authentication, or by the owner's admin principal; by an API key only where the row takes keys and the app lets this one do it.

Adapter\: `access`

Admitted by\: `access`, which decides itself who may call this

After a lost answer\: [`x-resend`](#sending-a-write-again) no client sends it again by itself

Request body\: JSON [`NameRequest`](#shape-namerequest)

Parameters of auth.passkeys.rename

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `id` | path | yes | integer | `1` to `9007199254740991` | |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. The adapter access reads it where this row acts on the session or the API key of the request\: a write by a signed-in session must name its account, a key none, and another account is refused account\_mismatch. Where nobody is known yet, such as at a sign-in, it is ignored. |

Answers of auth.passkeys.rename

| Status | Answer |
| --- | --- |
| 204 No Content | no body |

Reasons of auth.passkeys.rename

| Code | Reasons |
| --- | --- |
| `auth_session_expired` | `old_cookie`, `session_gone` |
| `bad_body` | `body`, `malformed_json`, `trailing_data` |
| `invalid_body` | `body`, `label_disallowed_character`, `label_too_long`, `unknown_field` |
| `unsupported_media_type` | `content_type` |

Errors of auth.passkeys.rename

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`auth_mixed_credentials`](#errors), [`bad_body`](#errors), [`invalid_body`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`person_required`](#errors), [`auth_https_required`](#errors), [`auth_cross_origin`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`account_mismatch`](#errors), [`wire_mismatch`](#errors) |
| 413 Request Entity Too Large | [`body_too_large`](#errors) |
| 415 Unsupported Media Type | [`unsupported_media_type`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 503 Service Unavailable | [`accounts_unavailable`](#errors) |

### `POST /api/auth/password/remove` auth.password.remove

Removes the account's password

Removes the account's password.

Access\: a signed-in session, after a recent step-up, a person's own session and never an API key

Credentials\: `session` (cookie `__Host-seadex_scout_session`)

Person only\: Reachable only by a person's own session, stepped up where the row requires recent authentication, or by the owner's admin principal; by an API key only where the row takes keys and the app lets this one do it.

Adapter\: `access`

Admitted by\: `access`, which decides itself who may call this

After a lost answer\: [`x-resend`](#sending-a-write-again) no client sends it again by itself

Request body\: JSON [`PasswordRemoveRequest`](#shape-passwordremoverequest)

Parameters of auth.password.remove

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. The adapter access reads it where this row acts on the session or the API key of the request\: a write by a signed-in session must name its account, a key none, and another account is refused account\_mismatch. Where nobody is known yet, such as at a sign-in, it is ignored. |

Answers of auth.password.remove

| Status | Answer |
| --- | --- |
| 204 No Content | no body |

Reasons of auth.password.remove

| Code | Reasons |
| --- | --- |
| `auth_last_method` | `owner_needs_break_glass` |
| `auth_session_expired` | `old_cookie`, `session_gone` |
| `bad_body` | `body`, `malformed_json`, `trailing_data` |
| `invalid_body` | `body`, `unknown_field` |
| `unsupported_media_type` | `content_type` |

Errors of auth.password.remove

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`auth_mixed_credentials`](#errors), [`bad_body`](#errors), [`invalid_body`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_recent_auth_required`](#errors), [`person_required`](#errors), [`auth_https_required`](#errors), [`auth_cross_origin`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`auth_last_method`](#errors), [`account_mismatch`](#errors), [`wire_mismatch`](#errors) |
| 413 Request Entity Too Large | [`body_too_large`](#errors) |
| 415 Unsupported Media Type | [`unsupported_media_type`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 503 Service Unavailable | [`auth_busy`](#errors), [`accounts_unavailable`](#errors) |

### `POST /api/auth/password/set` auth.password.set

Sets or changes the account's password and answers any new recovery code

Sets or changes the account's password and answers any new recovery code.

Access\: a signed-in session, after a recent step-up, a person's own session and never an API key

Credentials\: `session` (cookie `__Host-seadex_scout_session`)

Person only\: Reachable only by a person's own session, stepped up where the row requires recent authentication, or by the owner's admin principal; by an API key only where the row takes keys and the app lets this one do it.

Shown once\: the answer carries a secret shown once, which no later call answers again

Adapter\: `access`

Admitted by\: `access`, which decides itself who may call this

After a lost answer\: [`x-resend`](#sending-a-write-again) no client sends it again by itself

Request body\: JSON [`PasswordChangeRequest`](#shape-passwordchangerequest)

Parameters of auth.password.set

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. The adapter access reads it where this row acts on the session or the API key of the request\: a write by a signed-in session must name its account, a key none, and another account is refused account\_mismatch. Where nobody is known yet, such as at a sign-in, it is ignored. |

Answers of auth.password.set

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`RecoveryCodeIssuedResponse`](#shape-recoverycodeissuedresponse) |

Reasons of auth.password.set

| Code | Reasons |
| --- | --- |
| `auth_password_rejected` | `breached`, `common`, `contains_forbidden_word`, `contains_username`, `too_long`, `too_short`, `unchanged` |
| `auth_session_expired` | `old_cookie`, `session_gone` |
| `bad_body` | `body`, `malformed_json`, `trailing_data` |
| `invalid_body` | `body`, `current_password_required`, `unknown_field` |
| `unsupported_media_type` | `content_type` |

Errors of auth.password.set

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`auth_mixed_credentials`](#errors), [`bad_body`](#errors), [`invalid_body`](#errors), [`auth_password_rejected`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_recent_auth_required`](#errors), [`person_required`](#errors), [`auth_https_required`](#errors), [`auth_password_owner_only`](#errors), [`auth_cross_origin`](#errors), [`auth_sso_only`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`account_mismatch`](#errors), [`wire_mismatch`](#errors) |
| 413 Request Entity Too Large | [`body_too_large`](#errors) |
| 415 Unsupported Media Type | [`unsupported_media_type`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 503 Service Unavailable | [`auth_busy`](#errors), [`accounts_unavailable`](#errors), [`auth_breach_check_unavailable`](#errors) |

### `POST /api/auth/pending/passkey/begin` auth.pending.passkey.begin

Starts the passkey registration a pending sign-in enrols, unless the request's Origin header names another page

Starts the passkey registration a pending sign-in enrols, unless the request's Origin header names another page.

Access\: public\: no credential

Adapter\: `access`

Admitted by\: `access`, which decides itself who may call this

After a lost answer\: [`x-resend`](#sending-a-write-again) no client sends it again by itself

Request body\: JSON [`TicketRequest`](#shape-ticketrequest)

Parameters of auth.pending.passkey.begin

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. The adapter access reads it where this row acts on the session or the API key of the request\: a write by a signed-in session must name its account, a key none, and another account is refused account\_mismatch. Where nobody is known yet, such as at a sign-in, it is ignored. |

Answers of auth.pending.passkey.begin

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`CeremonyResponse`](#shape-ceremonyresponse) |

Reasons of auth.pending.passkey.begin

| Code | Reasons |
| --- | --- |
| `auth_origin_refused` | `host_not_covered`, `insecure_scheme`, `ip_host`, `no_origin`, `not_allowlisted` |
| `bad_body` | `body`, `malformed_json`, `trailing_data` |
| `invalid_body` | `body`, `unknown_field` |
| `unsupported_media_type` | `content_type` |

Errors of auth.pending.passkey.begin

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`auth_mixed_credentials`](#errors), [`bad_body`](#errors), [`invalid_body`](#errors), [`auth_passkeys_unavailable`](#errors), [`auth_origin_refused`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_token_invalid`](#errors) |
| 403 Forbidden | [`auth_https_required`](#errors), [`auth_cross_origin`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`wire_mismatch`](#errors) |
| 413 Request Entity Too Large | [`body_too_large`](#errors) |
| 415 Unsupported Media Type | [`unsupported_media_type`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 503 Service Unavailable | [`accounts_unavailable`](#errors) |

### `POST /api/auth/pending/passkey/finish` auth.pending.passkey.finish

Finishes a pending sign-in's passkey registration and signs in, or answers a temporary password's replacement set, with no session

Finishes a pending sign-in's passkey registration and signs in, or answers a temporary password's replacement set, with no session.

Access\: public\: no credential

Shown once\: the answer carries a secret shown once, which no later call answers again

Adapter\: `access`

Admitted by\: `access`, which decides itself who may call this

After a lost answer\: [`x-resend`](#sending-a-write-again) no client sends it again by itself

Request body\: JSON [`RegistrationResponseJSON`](#shape-registrationresponsejson)

Parameters of auth.pending.passkey.finish

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `X-Auth-Ceremony` | header | yes | string | `1` to `4096` bytes; pattern `"^[\\x20-\\x7E]*$"` | |
| `X-Auth-Trusted-Device` | header | no | boolean | | |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. The adapter access reads it where this row acts on the session or the API key of the request\: a write by a signed-in session must name its account, a key none, and another account is refused account\_mismatch. Where nobody is known yet, such as at a sign-in, it is ignored. |

Answers of auth.pending.passkey.finish

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`EnrolmentOutcome`](#shape-enrolmentoutcome) |

Reasons of auth.pending.passkey.finish

| Code | Reasons |
| --- | --- |
| `auth_forbidden` | `single_owner`, and reasons not listed here |
| `auth_registration_closed` | `full` |
| `bad_body` | `body`, `malformed_json`, `trailing_data` |
| `invalid_body` | `body` |
| `unsupported_media_type` | `content_type` |

Errors of auth.pending.passkey.finish

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`auth_mixed_credentials`](#errors), [`bad_body`](#errors), [`invalid_body`](#errors), [`auth_passkeys_unavailable`](#errors), [`auth_not_discoverable`](#errors), [`auth_registration_failed`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_setup_token_required`](#errors), [`auth_token_invalid`](#errors), [`auth_ceremony_invalid`](#errors) |
| 403 Forbidden | [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`auth_registration_closed`](#errors), [`auth_cross_origin`](#errors), [`auth_sso_only`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`auth_username_taken`](#errors), [`auth_setup_complete`](#errors), [`auth_duplicate_credential`](#errors), [`wire_mismatch`](#errors) |
| 413 Request Entity Too Large | [`body_too_large`](#errors) |
| 415 Unsupported Media Type | [`unsupported_media_type`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 503 Service Unavailable | [`auth_busy`](#errors), [`accounts_unavailable`](#errors) |

### `POST /api/auth/pending/totp/begin` auth.pending.totp.begin

Draws an authenticator app secret for a pending sign-in to enrol

Draws an authenticator app secret for a pending sign-in to enrol.

Access\: public\: no credential

Shown once\: the answer carries a secret shown once, which no later call answers again

Adapter\: `access`

Admitted by\: `access`, which decides itself who may call this

After a lost answer\: [`x-resend`](#sending-a-write-again) no client sends it again by itself

Request body\: JSON [`TicketRequest`](#shape-ticketrequest)

Parameters of auth.pending.totp.begin

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. The adapter access reads it where this row acts on the session or the API key of the request\: a write by a signed-in session must name its account, a key none, and another account is refused account\_mismatch. Where nobody is known yet, such as at a sign-in, it is ignored. |

Answers of auth.pending.totp.begin

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`PendingTOTPBeginResponse`](#shape-pendingtotpbeginresponse) |

Reasons of auth.pending.totp.begin

| Code | Reasons |
| --- | --- |
| `bad_body` | `body`, `malformed_json`, `trailing_data` |
| `invalid_body` | `body`, `unknown_field` |
| `unsupported_media_type` | `content_type` |

Errors of auth.pending.totp.begin

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`auth_mixed_credentials`](#errors), [`bad_body`](#errors), [`invalid_body`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_token_invalid`](#errors) |
| 403 Forbidden | [`auth_https_required`](#errors), [`auth_totp_disabled`](#errors), [`auth_cross_origin`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`wire_mismatch`](#errors) |
| 413 Request Entity Too Large | [`body_too_large`](#errors) |
| 415 Unsupported Media Type | [`unsupported_media_type`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 503 Service Unavailable | [`accounts_unavailable`](#errors) |

### `POST /api/auth/pending/totp/finish` auth.pending.totp.finish

Enrols a pending sign-in's authenticator app with its first code and signs in, or answers a temporary password's replacement set, with no session

Enrols a pending sign-in's authenticator app with its first code and signs in, or answers a temporary password's replacement set, with no session.

Access\: public\: no credential

Shown once\: the answer carries a secret shown once, which no later call answers again

Adapter\: `access`

Admitted by\: `access`, which decides itself who may call this

After a lost answer\: [`x-resend`](#sending-a-write-again) no client sends it again by itself

Request body\: JSON [`CodeRequest`](#shape-coderequest)

Parameters of auth.pending.totp.finish

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `X-Auth-Trusted-Device` | header | no | boolean | | |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. The adapter access reads it where this row acts on the session or the API key of the request\: a write by a signed-in session must name its account, a key none, and another account is refused account\_mismatch. Where nobody is known yet, such as at a sign-in, it is ignored. |

Answers of auth.pending.totp.finish

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`EnrolmentOutcome`](#shape-enrolmentoutcome) |

Reasons of auth.pending.totp.finish

| Code | Reasons |
| --- | --- |
| `auth_code_invalid` | `code_invalid` |
| `auth_forbidden` | `single_owner`, and reasons not listed here |
| `auth_registration_closed` | `full` |
| `bad_body` | `body`, `malformed_json`, `trailing_data` |
| `invalid_body` | `body`, `unknown_field` |
| `unsupported_media_type` | `content_type` |

Errors of auth.pending.totp.finish

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`auth_mixed_credentials`](#errors), [`bad_body`](#errors), [`invalid_body`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_code_invalid`](#errors), [`auth_setup_token_required`](#errors), [`auth_token_invalid`](#errors) |
| 403 Forbidden | [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`auth_totp_disabled`](#errors), [`auth_registration_closed`](#errors), [`auth_cross_origin`](#errors), [`auth_sso_only`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`auth_username_taken`](#errors), [`auth_setup_complete`](#errors), [`wire_mismatch`](#errors) |
| 413 Request Entity Too Large | [`body_too_large`](#errors) |
| 415 Unsupported Media Type | [`unsupported_media_type`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 503 Service Unavailable | [`auth_busy`](#errors), [`accounts_unavailable`](#errors) |

### `POST /api/auth/profile/set-display-name` auth.profile.set\_display\_name

Updates the signed-in account's profile

Updates the signed-in account's profile.

Access\: a signed-in session, a person's own session and never an API key

Credentials\: `session` (cookie `__Host-seadex_scout_session`)

Person only\: Reachable only by a person's own session, stepped up where the row requires recent authentication, or by the owner's admin principal; by an API key only where the row takes keys and the app lets this one do it.

Adapter\: `access`

Admitted by\: `access`, which decides itself who may call this

After a lost answer\: [`x-resend`](#sending-a-write-again) no client sends it again by itself

Request body\: JSON [`ProfileRequest`](#shape-profilerequest)

Parameters of auth.profile.set\_display\_name

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. The adapter access reads it where this row acts on the session or the API key of the request\: a write by a signed-in session must name its account, a key none, and another account is refused account\_mismatch. Where nobody is known yet, such as at a sign-in, it is ignored. |

Answers of auth.profile.set\_display\_name

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`MeResponse`](#shape-meresponse) |

Reasons of auth.profile.set\_display\_name

| Code | Reasons |
| --- | --- |
| `auth_session_expired` | `old_cookie`, `session_gone` |
| `bad_body` | `body`, `malformed_json`, `trailing_data` |
| `invalid_body` | `body`, `display_name_disallowed_character`, `display_name_too_long`, `unknown_field` |
| `unsupported_media_type` | `content_type` |

Errors of auth.profile.set\_display\_name

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`auth_mixed_credentials`](#errors), [`bad_body`](#errors), [`invalid_body`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`person_required`](#errors), [`auth_https_required`](#errors), [`auth_cross_origin`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`account_mismatch`](#errors), [`wire_mismatch`](#errors) |
| 413 Request Entity Too Large | [`body_too_large`](#errors) |
| 415 Unsupported Media Type | [`unsupported_media_type`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 503 Service Unavailable | [`accounts_unavailable`](#errors) |

### `POST /api/auth/recovery-code` auth.recovery\_code

Replaces the account's recovery code after a second-factor proof

Replaces the account's recovery code after a second-factor proof.

Access\: a signed-in session, after a recent step-up, a person's own session and never an API key

Credentials\: `session` (cookie `__Host-seadex_scout_session`)

Person only\: Reachable only by a person's own session, stepped up where the row requires recent authentication, or by the owner's admin principal; by an API key only where the row takes keys and the app lets this one do it.

Shown once\: the answer carries a secret shown once, which no later call answers again

Adapter\: `access`

Admitted by\: `access`, which decides itself who may call this

After a lost answer\: [`x-resend`](#sending-a-write-again) no client sends it again by itself

Request body\: JSON [`SecondFactorProof`](#shape-secondfactorproof)

Parameters of auth.recovery\_code

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. The adapter access reads it where this row acts on the session or the API key of the request\: a write by a signed-in session must name its account, a key none, and another account is refused account\_mismatch. Where nobody is known yet, such as at a sign-in, it is ignored. |

Answers of auth.recovery\_code

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`RecoveryCodeResponse`](#shape-recoverycoderesponse) |

Reasons of auth.recovery\_code

| Code | Reasons |
| --- | --- |
| `auth_code_invalid` | `code_invalid`, `code_reused`, `method_locked` |
| `auth_session_expired` | `old_cookie`, `session_gone` |
| `bad_body` | `body`, `malformed_json`, `trailing_data` |
| `invalid_body` | `body`, `second_factor_proof_required`, `unknown_field` |
| `unsupported_media_type` | `content_type` |

Errors of auth.recovery\_code

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`auth_mixed_credentials`](#errors), [`bad_body`](#errors), [`invalid_body`](#errors), [`auth_passkeys_unavailable`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors), [`auth_code_invalid`](#errors), [`auth_ceremony_invalid`](#errors), [`auth_unknown_credential`](#errors), [`auth_assertion_failed`](#errors) |
| 403 Forbidden | [`auth_recent_auth_required`](#errors), [`person_required`](#errors), [`auth_https_required`](#errors), [`auth_totp_disabled`](#errors), [`auth_cross_origin`](#errors), [`auth_sso_only`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`account_mismatch`](#errors), [`wire_mismatch`](#errors) |
| 413 Request Entity Too Large | [`body_too_large`](#errors) |
| 415 Unsupported Media Type | [`unsupported_media_type`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 503 Service Unavailable | [`auth_busy`](#errors), [`accounts_unavailable`](#errors), [`auth_second_factor_unavailable`](#errors) |

### `GET /api/auth/rights` auth.rights

Lists what people and API keys may do in this app, as a form shows it

Lists what people and API keys may do in this app, as a form shows it.

Access\: a signed-in session, a person's own session and never an API key

Credentials\: `session` (cookie `__Host-seadex_scout_session`)

Person only\: Reachable only by a person's own session, stepped up where the row requires recent authentication, or by the owner's admin principal; by an API key only where the row takes keys and the app lets this one do it.

Adapter\: `access`

Admitted by\: `access`, which decides itself who may call this

Answers of auth.rights

| Status | Answer |
| --- | --- |
| 200 OK | JSON array of [`Right`](#shape-right) or null |

Reasons of auth.rights

| Code | Reasons |
| --- | --- |
| `auth_session_expired` | `old_cookie` |

Errors of auth.rights

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`person_required`](#errors), [`auth_https_required`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`account_mismatch`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 503 Service Unavailable | [`accounts_unavailable`](#errors) |

### `GET /api/auth/security-log` auth.security\_log

Answers a page of the security log

Answers a page of the security log.

Access\: an API key with scope `api_keys`

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `api_keys` or `key` (HTTP bearer) with scope `api_keys`

Adapter\: `access`

Admitted by\: `access`, which decides itself who may call this

Parameters of auth.security\_log

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `kind` | query | no | array of string | `0` to `128` items; one name=value per element | |
| `sort` | query | no | [`LogOrder`](#shape-logorder) | | |
| `user` | query | no | integer | `1` to `9007199254740991` | |
| `actor` | query | no | integer | `1` to `9007199254740991` | |
| `actor_key` | query | no | integer | `1` to `9007199254740991` | |
| `seq_from` | query | no | integer | `1` to `9007199254740991` | |
| `seq_to` | query | no | integer | `1` to `9007199254740991` | |
| `limit` | query | no | integer | `1` to `500` | |

Answers of auth.security\_log

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`SecurityLogView`](#shape-securitylogview) |

Reasons of auth.security\_log

| Code | Reasons |
| --- | --- |
| `auth_forbidden` | , and reasons not listed here |
| `auth_session_expired` | `old_cookie` |
| `bad_query` | `log_id`, `log_kind`, `log_limit`, `log_range` |

Errors of auth.security\_log

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`auth_mixed_credentials`](#errors), [`bad_query`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`person_required`](#errors), [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`account_mismatch`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 503 Service Unavailable | [`accounts_unavailable`](#errors) |

### `POST /api/auth/session/present` auth.session.present

Reports that a page of the current session is open in front of its person, which counts as a use of it

Reports that a page of the current session is open in front of its person, which counts as a use of it.

Access\: a signed-in session, a person's own session and never an API key

Credentials\: `session` (cookie `__Host-seadex_scout_session`)

Person only\: Reachable only by a person's own session, stepped up where the row requires recent authentication, or by the owner's admin principal; by an API key only where the row takes keys and the app lets this one do it.

Adapter\: `access`

Admitted by\: `access`, which decides itself who may call this

After a lost answer\: [`x-resend`](#sending-a-write-again) no client sends it again by itself

Parameters of auth.session.present

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. The adapter access reads it where this row acts on the session or the API key of the request\: a write by a signed-in session must name its account, a key none, and another account is refused account\_mismatch. Where nobody is known yet, such as at a sign-in, it is ignored. |

Answers of auth.session.present

| Status | Answer |
| --- | --- |
| 204 No Content | no body |

Reasons of auth.session.present

| Code | Reasons |
| --- | --- |
| `auth_session_expired` | `old_cookie` |

Errors of auth.session.present

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`person_required`](#errors), [`auth_https_required`](#errors), [`auth_cross_origin`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`account_mismatch`](#errors), [`wire_mismatch`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 503 Service Unavailable | [`accounts_unavailable`](#errors) |

### `POST /api/auth/session/renew` auth.session.renew

Gives the current session another cookie once its own is an hour old, when the page of somebody using it asks

Gives the current session another cookie once its own is an hour old, when the page of somebody using it asks.

Access\: a signed-in session, a person's own session and never an API key

Credentials\: `session` (cookie `__Host-seadex_scout_session`)

Person only\: Reachable only by a person's own session, stepped up where the row requires recent authentication, or by the owner's admin principal; by an API key only where the row takes keys and the app lets this one do it.

Adapter\: `access`

Admitted by\: `access`, which decides itself who may call this

After a lost answer\: [`x-resend`](#sending-a-write-again) no client sends it again by itself

Parameters of auth.session.renew

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. The adapter access reads it where this row acts on the session or the API key of the request\: a write by a signed-in session must name its account, a key none, and another account is refused account\_mismatch. Where nobody is known yet, such as at a sign-in, it is ignored. |

Answers of auth.session.renew

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`SessionRenewedResponse`](#shape-sessionrenewedresponse) |

Reasons of auth.session.renew

| Code | Reasons |
| --- | --- |
| `auth_session_expired` | `old_cookie`, `session_gone` |

Errors of auth.session.renew

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`person_required`](#errors), [`auth_https_required`](#errors), [`auth_cross_origin`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`account_mismatch`](#errors), [`wire_mismatch`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 503 Service Unavailable | [`accounts_unavailable`](#errors) |

### `GET /api/auth/sessions` auth.sessions

Lists the account's sessions

Lists the account's sessions.

Access\: a signed-in session, a person's own session and never an API key

Credentials\: `session` (cookie `__Host-seadex_scout_session`)

Person only\: Reachable only by a person's own session, stepped up where the row requires recent authentication, or by the owner's admin principal; by an API key only where the row takes keys and the app lets this one do it.

Adapter\: `access`

Admitted by\: `access`, which decides itself who may call this

Answers of auth.sessions

| Status | Answer |
| --- | --- |
| 200 OK | JSON array of [`SessionView`](#shape-sessionview) or null |

Reasons of auth.sessions

| Code | Reasons |
| --- | --- |
| `auth_session_expired` | `old_cookie` |

Errors of auth.sessions

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`person_required`](#errors), [`auth_https_required`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`account_mismatch`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 503 Service Unavailable | [`accounts_unavailable`](#errors) |

### `DELETE /api/auth/sessions/{id}` auth.sessions.delete

Ends one of the account's sessions

Ends one of the account's sessions.

Access\: a signed-in session, a person's own session and never an API key

Credentials\: `session` (cookie `__Host-seadex_scout_session`)

Person only\: Reachable only by a person's own session, stepped up where the row requires recent authentication, or by the owner's admin principal; by an API key only where the row takes keys and the app lets this one do it.

Adapter\: `access`

Admitted by\: `access`, which decides itself who may call this

After a lost answer\: [`x-resend`](#sending-a-write-again) no client sends it again by itself

Parameters of auth.sessions.delete

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `id` | path | yes | string | exactly `32` bytes | |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. The adapter access reads it where this row acts on the session or the API key of the request\: a write by a signed-in session must name its account, a key none, and another account is refused account\_mismatch. Where nobody is known yet, such as at a sign-in, it is ignored. |

Answers of auth.sessions.delete

| Status | Answer |
| --- | --- |
| 204 No Content | no body |

Reasons of auth.sessions.delete

| Code | Reasons |
| --- | --- |
| `auth_session_expired` | `old_cookie`, `session_gone` |

Errors of auth.sessions.delete

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`person_required`](#errors), [`auth_https_required`](#errors), [`auth_cross_origin`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`account_mismatch`](#errors), [`wire_mismatch`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 503 Service Unavailable | [`accounts_unavailable`](#errors) |

### `POST /api/auth/sessions/{id}/rename` auth.sessions.rename

Renames one of the account's sessions

Renames one of the account's sessions.

Access\: a signed-in session, a person's own session and never an API key

Credentials\: `session` (cookie `__Host-seadex_scout_session`)

Person only\: Reachable only by a person's own session, stepped up where the row requires recent authentication, or by the owner's admin principal; by an API key only where the row takes keys and the app lets this one do it.

Adapter\: `access`

Admitted by\: `access`, which decides itself who may call this

After a lost answer\: [`x-resend`](#sending-a-write-again) no client sends it again by itself

Request body\: JSON [`NameRequest`](#shape-namerequest)

Parameters of auth.sessions.rename

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `id` | path | yes | string | exactly `32` bytes | |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. The adapter access reads it where this row acts on the session or the API key of the request\: a write by a signed-in session must name its account, a key none, and another account is refused account\_mismatch. Where nobody is known yet, such as at a sign-in, it is ignored. |

Answers of auth.sessions.rename

| Status | Answer |
| --- | --- |
| 204 No Content | no body |

Reasons of auth.sessions.rename

| Code | Reasons |
| --- | --- |
| `auth_session_expired` | `old_cookie`, `session_gone` |
| `bad_body` | `body`, `malformed_json`, `trailing_data` |
| `invalid_body` | `body`, `label_disallowed_character`, `label_too_long`, `unknown_field` |
| `unsupported_media_type` | `content_type` |

Errors of auth.sessions.rename

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`auth_mixed_credentials`](#errors), [`bad_body`](#errors), [`invalid_body`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`person_required`](#errors), [`auth_https_required`](#errors), [`auth_cross_origin`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`account_mismatch`](#errors), [`wire_mismatch`](#errors) |
| 413 Request Entity Too Large | [`body_too_large`](#errors) |
| 415 Unsupported Media Type | [`unsupported_media_type`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 503 Service Unavailable | [`accounts_unavailable`](#errors) |

### `POST /api/auth/sessions/revoke-others` auth.sessions.revoke\_others

Ends every session of the account but the current one

Ends every session of the account but the current one.

Access\: a signed-in session, after a recent step-up, a person's own session and never an API key

Credentials\: `session` (cookie `__Host-seadex_scout_session`)

Person only\: Reachable only by a person's own session, stepped up where the row requires recent authentication, or by the owner's admin principal; by an API key only where the row takes keys and the app lets this one do it.

Adapter\: `access`

Admitted by\: `access`, which decides itself who may call this

After a lost answer\: [`x-resend`](#sending-a-write-again) no client sends it again by itself

Parameters of auth.sessions.revoke\_others

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. The adapter access reads it where this row acts on the session or the API key of the request\: a write by a signed-in session must name its account, a key none, and another account is refused account\_mismatch. Where nobody is known yet, such as at a sign-in, it is ignored. |

Answers of auth.sessions.revoke\_others

| Status | Answer |
| --- | --- |
| 204 No Content | no body |

Reasons of auth.sessions.revoke\_others

| Code | Reasons |
| --- | --- |
| `auth_session_expired` | `old_cookie`, `session_gone` |

Errors of auth.sessions.revoke\_others

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_recent_auth_required`](#errors), [`person_required`](#errors), [`auth_https_required`](#errors), [`auth_cross_origin`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`account_mismatch`](#errors), [`wire_mismatch`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 503 Service Unavailable | [`accounts_unavailable`](#errors) |

### `POST /api/auth/setup/password` auth.setup.password

Creates the first account with a password and answers a session or a pending sign-in

Creates the first account with a password and answers a session or a pending sign-in.

Access\: public\: no credential

Shown once\: the answer carries a secret shown once, which no later call answers again

Adapter\: `access`

Admitted by\: `access`, which decides itself who may call this

After a lost answer\: [`x-resend`](#sending-a-write-again) no client sends it again by itself

Request body\: JSON [`SetupPasswordRequest`](#shape-setuppasswordrequest)

Parameters of auth.setup.password

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `X-Auth-Trusted-Device` | header | no | boolean | | |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. The adapter access reads it where this row acts on the session or the API key of the request\: a write by a signed-in session must name its account, a key none, and another account is refused account\_mismatch. Where nobody is known yet, such as at a sign-in, it is ignored. |

Answers of auth.setup.password

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`SignInOutcome`](#shape-signinoutcome) |

Reasons of auth.setup.password

| Code | Reasons |
| --- | --- |
| `auth_forbidden` | `no_usable_method`, and reasons not listed here |
| `auth_password_rejected` | `breached`, `common`, `contains_forbidden_word`, `contains_username`, `too_long`, `too_short` |
| `auth_username_invalid` | `disallowed_character`, `empty`, `not_an_address`, `too_long` |
| `bad_body` | `body`, `malformed_json`, `trailing_data` |
| `bad_query` | `token_in_query` |
| `invalid_body` | `body`, `unknown_field` |
| `unsupported_media_type` | `content_type` |

Errors of auth.setup.password

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`auth_mixed_credentials`](#errors), [`bad_body`](#errors), [`invalid_body`](#errors), [`bad_query`](#errors), [`auth_username_invalid`](#errors), [`auth_password_rejected`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_setup_token_required`](#errors), [`auth_token_invalid`](#errors) |
| 403 Forbidden | [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`auth_cross_origin`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`auth_setup_complete`](#errors), [`wire_mismatch`](#errors) |
| 413 Request Entity Too Large | [`body_too_large`](#errors) |
| 415 Unsupported Media Type | [`unsupported_media_type`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 503 Service Unavailable | [`auth_busy`](#errors), [`accounts_unavailable`](#errors), [`auth_breach_check_unavailable`](#errors) |

### `GET /api/auth/state` auth.state

Answers what the sign-in screen offers\: setup, the sign-in methods and what needs HTTPS

Answers what the sign-in screen offers\: setup, the sign-in methods and what needs HTTPS.

Access\: public\: no credential

Adapter\: `access`

Admitted by\: `access`, which decides itself who may call this

Answers of auth.state

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`StateResponse`](#shape-stateresponse) |

Errors of auth.state

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 403 Forbidden | [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`auth_https_required`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 503 Service Unavailable | [`accounts_unavailable`](#errors) |

### `POST /api/auth/stepup/code` auth.stepup.code

Steps up the current session with an authenticator app code

Steps up the current session with an authenticator app code.

Access\: a signed-in session, a person's own session and never an API key

Credentials\: `session` (cookie `__Host-seadex_scout_session`)

Person only\: Reachable only by a person's own session, stepped up where the row requires recent authentication, or by the owner's admin principal; by an API key only where the row takes keys and the app lets this one do it.

Adapter\: `access`

Admitted by\: `access`, which decides itself who may call this

After a lost answer\: [`x-resend`](#sending-a-write-again) no client sends it again by itself

Request body\: JSON [`StepUpCodeRequest`](#shape-stepupcoderequest)

Parameters of auth.stepup.code

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. The adapter access reads it where this row acts on the session or the API key of the request\: a write by a signed-in session must name its account, a key none, and another account is refused account\_mismatch. Where nobody is known yet, such as at a sign-in, it is ignored. |

Answers of auth.stepup.code

| Status | Answer |
| --- | --- |
| 204 No Content | no body |

Reasons of auth.stepup.code

| Code | Reasons |
| --- | --- |
| `auth_code_invalid` | `code_invalid`, `code_reused`, `method_locked` |
| `auth_session_expired` | `old_cookie`, `session_gone` |
| `bad_body` | `body`, `malformed_json`, `trailing_data` |
| `invalid_body` | `body`, `unknown_field` |
| `unsupported_media_type` | `content_type` |

Errors of auth.stepup.code

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`auth_mixed_credentials`](#errors), [`bad_body`](#errors), [`invalid_body`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors), [`auth_code_invalid`](#errors) |
| 403 Forbidden | [`person_required`](#errors), [`auth_https_required`](#errors), [`auth_totp_disabled`](#errors), [`auth_cross_origin`](#errors), [`auth_sso_only`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`account_mismatch`](#errors), [`wire_mismatch`](#errors) |
| 413 Request Entity Too Large | [`body_too_large`](#errors) |
| 415 Unsupported Media Type | [`unsupported_media_type`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 503 Service Unavailable | [`accounts_unavailable`](#errors), [`auth_second_factor_unavailable`](#errors) |

### `POST /api/auth/stepup/passkey/begin` auth.stepup.passkey.begin

Starts the passkey assertion that steps up the current session, unless the request's Origin header names another page

Starts the passkey assertion that steps up the current session, unless the request's Origin header names another page.

Access\: a signed-in session, a person's own session and never an API key

Credentials\: `session` (cookie `__Host-seadex_scout_session`)

Person only\: Reachable only by a person's own session, stepped up where the row requires recent authentication, or by the owner's admin principal; by an API key only where the row takes keys and the app lets this one do it.

Adapter\: `access`

Admitted by\: `access`, which decides itself who may call this

After a lost answer\: [`x-resend`](#sending-a-write-again) no client sends it again by itself

Parameters of auth.stepup.passkey.begin

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. The adapter access reads it where this row acts on the session or the API key of the request\: a write by a signed-in session must name its account, a key none, and another account is refused account\_mismatch. Where nobody is known yet, such as at a sign-in, it is ignored. |

Answers of auth.stepup.passkey.begin

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`CeremonyResponse`](#shape-ceremonyresponse) |

Reasons of auth.stepup.passkey.begin

| Code | Reasons |
| --- | --- |
| `auth_origin_refused` | `host_not_covered`, `insecure_scheme`, `ip_host`, `no_origin`, `not_allowlisted` |
| `auth_session_expired` | `old_cookie`, `session_gone` |

Errors of auth.stepup.passkey.begin

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`auth_mixed_credentials`](#errors), [`auth_passkeys_unavailable`](#errors), [`auth_origin_refused`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`person_required`](#errors), [`auth_https_required`](#errors), [`auth_cross_origin`](#errors), [`auth_sso_only`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`account_mismatch`](#errors), [`wire_mismatch`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 503 Service Unavailable | [`accounts_unavailable`](#errors) |

### `POST /api/auth/stepup/passkey/finish` auth.stepup.passkey.finish

Finishes the passkey assertion that steps up the current session

Finishes the passkey assertion that steps up the current session.

Access\: a signed-in session, a person's own session and never an API key

Credentials\: `session` (cookie `__Host-seadex_scout_session`)

Person only\: Reachable only by a person's own session, stepped up where the row requires recent authentication, or by the owner's admin principal; by an API key only where the row takes keys and the app lets this one do it.

Adapter\: `access`

Admitted by\: `access`, which decides itself who may call this

After a lost answer\: [`x-resend`](#sending-a-write-again) no client sends it again by itself

Request body\: JSON [`AuthenticationResponseJSON`](#shape-authenticationresponsejson)

Parameters of auth.stepup.passkey.finish

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `X-Auth-Ceremony` | header | yes | string | `1` to `4096` bytes; pattern `"^[\\x20-\\x7E]*$"` | |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. The adapter access reads it where this row acts on the session or the API key of the request\: a write by a signed-in session must name its account, a key none, and another account is refused account\_mismatch. Where nobody is known yet, such as at a sign-in, it is ignored. |

Answers of auth.stepup.passkey.finish

| Status | Answer |
| --- | --- |
| 204 No Content | no body |

Reasons of auth.stepup.passkey.finish

| Code | Reasons |
| --- | --- |
| `auth_session_expired` | `old_cookie`, `session_gone` |
| `bad_body` | `body`, `malformed_json`, `trailing_data` |
| `invalid_body` | `body` |
| `unsupported_media_type` | `content_type` |

Errors of auth.stepup.passkey.finish

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`auth_mixed_credentials`](#errors), [`bad_body`](#errors), [`invalid_body`](#errors), [`auth_passkeys_unavailable`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors), [`auth_ceremony_invalid`](#errors), [`auth_unknown_credential`](#errors), [`auth_assertion_failed`](#errors) |
| 403 Forbidden | [`person_required`](#errors), [`auth_https_required`](#errors), [`auth_cross_origin`](#errors), [`auth_sso_only`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`account_mismatch`](#errors), [`wire_mismatch`](#errors) |
| 413 Request Entity Too Large | [`body_too_large`](#errors) |
| 415 Unsupported Media Type | [`unsupported_media_type`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 503 Service Unavailable | [`accounts_unavailable`](#errors) |

### `POST /api/auth/stepup/password` auth.stepup.password

Steps up the current session with the account's password, and a code of the authenticator app beside it for whoever has one

Steps up the current session with the account's password, and a code of the authenticator app beside it for whoever has one.

Access\: a signed-in session, a person's own session and never an API key

Credentials\: `session` (cookie `__Host-seadex_scout_session`)

Person only\: Reachable only by a person's own session, stepped up where the row requires recent authentication, or by the owner's admin principal; by an API key only where the row takes keys and the app lets this one do it.

Adapter\: `access`

Admitted by\: `access`, which decides itself who may call this

After a lost answer\: [`x-resend`](#sending-a-write-again) no client sends it again by itself

Request body\: JSON [`PasswordRequest`](#shape-passwordrequest)

Parameters of auth.stepup.password

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. The adapter access reads it where this row acts on the session or the API key of the request\: a write by a signed-in session must name its account, a key none, and another account is refused account\_mismatch. Where nobody is known yet, such as at a sign-in, it is ignored. |

Answers of auth.stepup.password

| Status | Answer |
| --- | --- |
| 204 No Content | no body |

Reasons of auth.stepup.password

| Code | Reasons |
| --- | --- |
| `auth_code_invalid` | `code_invalid`, `code_reused`, `method_locked` |
| `auth_second_factor_required` | `second_factor_held` |
| `auth_session_expired` | `old_cookie`, `session_gone` |
| `bad_body` | `body`, `malformed_json`, `trailing_data` |
| `invalid_body` | `body`, `unknown_field` |
| `unsupported_media_type` | `content_type` |

Errors of auth.stepup.password

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`auth_mixed_credentials`](#errors), [`bad_body`](#errors), [`invalid_body`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors), [`auth_code_invalid`](#errors) |
| 403 Forbidden | [`person_required`](#errors), [`auth_https_required`](#errors), [`auth_password_owner_only`](#errors), [`auth_second_factor_required`](#errors), [`auth_totp_disabled`](#errors), [`auth_cross_origin`](#errors), [`auth_sso_only`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`account_mismatch`](#errors), [`wire_mismatch`](#errors) |
| 413 Request Entity Too Large | [`body_too_large`](#errors) |
| 415 Unsupported Media Type | [`unsupported_media_type`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 503 Service Unavailable | [`auth_busy`](#errors), [`accounts_unavailable`](#errors), [`auth_second_factor_unavailable`](#errors) |

### `POST /api/auth/totp/begin` auth.totp.begin

Draws a new authenticator app secret for the account to enrol

Draws a new authenticator app secret for the account to enrol.

Access\: a signed-in session, after a recent step-up, a person's own session and never an API key

Credentials\: `session` (cookie `__Host-seadex_scout_session`)

Person only\: Reachable only by a person's own session, stepped up where the row requires recent authentication, or by the owner's admin principal; by an API key only where the row takes keys and the app lets this one do it.

Shown once\: the answer carries a secret shown once, which no later call answers again

Adapter\: `access`

Admitted by\: `access`, which decides itself who may call this

After a lost answer\: [`x-resend`](#sending-a-write-again) no client sends it again by itself

Parameters of auth.totp.begin

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. The adapter access reads it where this row acts on the session or the API key of the request\: a write by a signed-in session must name its account, a key none, and another account is refused account\_mismatch. Where nobody is known yet, such as at a sign-in, it is ignored. |

Answers of auth.totp.begin

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`TOTPBeginResponse`](#shape-totpbeginresponse) |

Reasons of auth.totp.begin

| Code | Reasons |
| --- | --- |
| `auth_forbidden` | `totp_needs_password` |
| `auth_session_expired` | `old_cookie`, `session_gone` |

Errors of auth.totp.begin

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_recent_auth_required`](#errors), [`person_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`auth_totp_disabled`](#errors), [`auth_cross_origin`](#errors), [`auth_sso_only`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`account_mismatch`](#errors), [`wire_mismatch`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 503 Service Unavailable | [`accounts_unavailable`](#errors) |

### `POST /api/auth/totp/finish` auth.totp.finish

Enrols or replaces the account's authenticator app and answers any new recovery code

Enrols or replaces the account's authenticator app and answers any new recovery code.

Access\: a signed-in session, after a recent step-up, a person's own session and never an API key

Credentials\: `session` (cookie `__Host-seadex_scout_session`)

Person only\: Reachable only by a person's own session, stepped up where the row requires recent authentication, or by the owner's admin principal; by an API key only where the row takes keys and the app lets this one do it.

Shown once\: the answer carries a secret shown once, which no later call answers again

Adapter\: `access`

Admitted by\: `access`, which decides itself who may call this

After a lost answer\: [`x-resend`](#sending-a-write-again) no client sends it again by itself

Request body\: JSON [`TOTPFinishRequest`](#shape-totpfinishrequest)

Parameters of auth.totp.finish

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. The adapter access reads it where this row acts on the session or the API key of the request\: a write by a signed-in session must name its account, a key none, and another account is refused account\_mismatch. Where nobody is known yet, such as at a sign-in, it is ignored. |

Answers of auth.totp.finish

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`RecoveryCodeIssuedResponse`](#shape-recoverycodeissuedresponse) |

Reasons of auth.totp.finish

| Code | Reasons |
| --- | --- |
| `auth_code_invalid` | `code_invalid`, `code_reused`, `current_code_invalid`, `method_locked` |
| `auth_forbidden` | `totp_needs_password` |
| `auth_session_expired` | `old_cookie`, `session_gone` |
| `bad_body` | `body`, `malformed_json`, `trailing_data` |
| `invalid_body` | `body`, `second_factor_proof_required`, `unknown_field` |
| `unsupported_media_type` | `content_type` |

Errors of auth.totp.finish

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`auth_mixed_credentials`](#errors), [`bad_body`](#errors), [`invalid_body`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors), [`auth_code_invalid`](#errors), [`auth_token_invalid`](#errors) |
| 403 Forbidden | [`auth_recent_auth_required`](#errors), [`person_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`auth_totp_disabled`](#errors), [`auth_cross_origin`](#errors), [`auth_sso_only`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`account_mismatch`](#errors), [`wire_mismatch`](#errors) |
| 413 Request Entity Too Large | [`body_too_large`](#errors) |
| 415 Unsupported Media Type | [`unsupported_media_type`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 503 Service Unavailable | [`auth_busy`](#errors), [`accounts_unavailable`](#errors), [`auth_second_factor_unavailable`](#errors) |

### `POST /api/auth/totp/remove` auth.totp.remove

Removes the account's authenticator app

Removes the account's authenticator app.

Access\: a signed-in session, a person's own session and never an API key

Credentials\: `session` (cookie `__Host-seadex_scout_session`)

Person only\: Reachable only by a person's own session, stepped up where the row requires recent authentication, or by the owner's admin principal; by an API key only where the row takes keys and the app lets this one do it.

Adapter\: `access`

Admitted by\: `access`, which decides itself who may call this

After a lost answer\: [`x-resend`](#sending-a-write-again) no client sends it again by itself

Request body\: JSON [`FactorRemovalRequest`](#shape-factorremovalrequest)

Parameters of auth.totp.remove

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. The adapter access reads it where this row acts on the session or the API key of the request\: a write by a signed-in session must name its account, a key none, and another account is refused account\_mismatch. Where nobody is known yet, such as at a sign-in, it is ignored. |

Answers of auth.totp.remove

| Status | Answer |
| --- | --- |
| 204 No Content | no body |

Reasons of auth.totp.remove

| Code | Reasons |
| --- | --- |
| `auth_code_invalid` | `code_invalid`, `code_reused`, `method_locked` |
| `auth_last_method` | `last_second_factor`, `owner_needs_break_glass` |
| `auth_session_expired` | `old_cookie`, `session_gone` |
| `bad_body` | `body`, `malformed_json`, `trailing_data` |
| `invalid_body` | `body`, `second_factor_proof_required`, `unknown_field` |
| `unsupported_media_type` | `content_type` |

Errors of auth.totp.remove

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`auth_mixed_credentials`](#errors), [`bad_body`](#errors), [`invalid_body`](#errors), [`auth_passkeys_unavailable`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors), [`auth_code_invalid`](#errors), [`auth_ceremony_invalid`](#errors), [`auth_unknown_credential`](#errors), [`auth_assertion_failed`](#errors) |
| 403 Forbidden | [`auth_recent_auth_required`](#errors), [`person_required`](#errors), [`auth_https_required`](#errors), [`auth_cross_origin`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`auth_last_method`](#errors), [`account_mismatch`](#errors), [`wire_mismatch`](#errors) |
| 413 Request Entity Too Large | [`body_too_large`](#errors) |
| 415 Unsupported Media Type | [`unsupported_media_type`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 503 Service Unavailable | [`accounts_unavailable`](#errors), [`auth_second_factor_unavailable`](#errors) |

### `GET /api/auth/webauthn/signals` auth.webauthn.signals

Answers the passkeys and user details the browser's WebAuthn signal calls report

Answers the passkeys and user details the browser's WebAuthn signal calls report.

Access\: a signed-in session, a person's own session and never an API key

Credentials\: `session` (cookie `__Host-seadex_scout_session`)

Person only\: Reachable only by a person's own session, stepped up where the row requires recent authentication, or by the owner's admin principal; by an API key only where the row takes keys and the app lets this one do it.

Adapter\: `access`

Admitted by\: `access`, which decides itself who may call this

Answers of auth.webauthn.signals

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`PasskeySignals`](#shape-passkeysignals) |

Reasons of auth.webauthn.signals

| Code | Reasons |
| --- | --- |
| `auth_session_expired` | `old_cookie`, `session_gone` |

Errors of auth.webauthn.signals

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`auth_mixed_credentials`](#errors), [`auth_passkeys_unavailable`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`person_required`](#errors), [`auth_https_required`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`account_mismatch`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 503 Service Unavailable | [`accounts_unavailable`](#errors) |

### `GET /.well-known/change-password` auth.well\_known.change\_password

Redirects a password manager to the app's change-password page

Redirects a password manager to the app's change-password page.

Access\: public\: no credential

Adapter\: `access`

Admitted by\: `access`, which decides itself who may call this

Answers of auth.well\_known.change\_password

| Status | Answer |
| --- | --- |
| 302 Found | no body; header `Location` |

Errors of auth.well\_known.change\_password

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 403 Forbidden | [`auth_https_required`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |

### `GET /.well-known/passkey-endpoints` auth.well\_known.passkey\_endpoints

Answers a credential manager the app's passkey pages and the algorithms a registration offers while passkeys work

Answers a credential manager the app's passkey pages and the algorithms a registration offers while passkeys work.

Access\: public\: no credential

Adapter\: `access`

Admitted by\: `access`, which decides itself who may call this

Answers of auth.well\_known.passkey\_endpoints

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`PasskeyEndpointsResponse`](#shape-passkeyendpointsresponse) |

Errors of auth.well\_known.passkey\_endpoints

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 403 Forbidden | [`auth_https_required`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 503 Service Unavailable | [`accounts_unavailable`](#errors) |

## Area `backups`

The backups of the app\: each night's, those by hand and by a key, and the way back to one. No call hands out a file.

### `GET /api/backups/attempts/{attempt}` backups.attempts.get

Read how an attempt went

Answers whether the backup is made, or its settings are back. The app knows the last twenty attempts until it ends. After that the list of the backups says what was made, and the history of the settings what was changed.

Access\: an API key with scope `settings`

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `settings` or `key` (HTTP bearer) with scope `settings`

Adapter\: `backupapi`

Parameters of backups.attempts.get

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `attempt` | path | yes | string | `1` to `255` bytes | |

Answers of backups.attempts.get

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`Attempt`](#shape-attempt) |

Errors of backups.attempts.get

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`backup_unknown`](#errors), [`invalid_path`](#errors), [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`backup_running`](#errors), [`backup_folder_gone`](#errors), [`backup_newer`](#errors), [`backup_older`](#errors), [`backup_damaged`](#errors), [`backup_other_app`](#errors), [`account_mismatch`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`store_damaged`](#errors), [`store_unavailable`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

### `POST /api/backups/back` backups.back

Go back to an earlier state

Replaces all data of the app with that of an earlier state, as bringing a backup back does.

Access\: a signed-in session with scope `settings`, after a recent full sign-in, a person's own session and never an API key

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `settings`

Person only\: Reachable only by a person's own session, stepped up where the row requires recent authentication, or by the owner's admin principal; by an API key only where the row takes keys and the app lets this one do it.

Adapter\: `backupapi`

After a lost answer\: [`x-resend`](#sending-a-write-again) no client sends it again by itself

Request body\: JSON [`Back`](#shape-back)

Parameters of backups.back

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. Required on a write by a signed-in session; a write with no principal may omit it. A request authenticated by anything but a session must omit it. A malformed value, or one naming another account, is refused account\_mismatch. |

Answers of backups.back

| Status | Answer |
| --- | --- |
| 202 Accepted | JSON [`Asked`](#shape-asked) |

Errors of backups.back

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`bad_body`](#errors), [`invalid_body`](#errors), [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_recent_auth_required`](#errors), [`person_required`](#errors), [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`backup_unknown`](#errors), [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`backup_running`](#errors), [`backup_not_agreed`](#errors), [`backup_newer`](#errors), [`backup_older`](#errors), [`backup_damaged`](#errors), [`backup_other_app`](#errors), [`backup_key_file_gone`](#errors), [`backup_folder_gone`](#errors), [`wire_mismatch`](#errors), [`account_mismatch`](#errors) |
| 413 Request Entity Too Large | [`body_too_large`](#errors) |
| 415 Unsupported Media Type | [`unsupported_media_type`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`store_damaged`](#errors), [`store_unavailable`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

### `GET /api/backups/folders` backups.folders

Read the folders to choose from

Answers the folders that can hold the backups, by name, whether each lies on the disk of the data, and which one is chosen.

Access\: an API key with scope `settings`

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `settings` or `key` (HTTP bearer) with scope `settings`

Adapter\: `backupapi`

Answers of backups.folders

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`Folders`](#shape-folders) |

Errors of backups.folders

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`backup_unknown`](#errors), [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`backup_running`](#errors), [`backup_folder_gone`](#errors), [`backup_newer`](#errors), [`backup_older`](#errors), [`backup_damaged`](#errors), [`backup_other_app`](#errors), [`account_mismatch`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`store_damaged`](#errors), [`store_unavailable`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

### `POST /api/backups/make` backups.make

Make a backup now

Begins a backup and answers the name of the attempt. Read that attempt until it has ended. An API key makes one in five minutes.

Access\: an API key with scope `settings`

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `settings` or `key` (HTTP bearer) with scope `settings`

Adapter\: `backupapi`

After a lost answer\: [`x-resend`](#sending-a-write-again) no client sends it again by itself

Parameters of backups.make

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. Required on a write by a signed-in session; a write with no principal may omit it. A request authenticated by anything but a session must omit it. A malformed value, or one naming another account, is refused account\_mismatch. |

Answers of backups.make

| Status | Answer |
| --- | --- |
| 202 Accepted | JSON [`Attempt`](#shape-attempt) |

Errors of backups.make

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`backup_unknown`](#errors), [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`backup_running`](#errors), [`backup_folder_gone`](#errors), [`backup_newer`](#errors), [`backup_older`](#errors), [`backup_damaged`](#errors), [`backup_other_app`](#errors), [`wire_mismatch`](#errors), [`account_mismatch`](#errors) |
| 429 Too Many Requests | [`backup_recent`](#errors), [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`store_damaged`](#errors), [`store_unavailable`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

### `POST /api/backups/move` backups.move

Choose the folder for the backups

Sends the backups to another folder from now on. Those that are there already stay where they are.

Access\: an API key with scope `settings`

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `settings` or `key` (HTTP bearer) with scope `settings`

Adapter\: `backupapi`

After a lost answer\: [`x-resend`](#sending-a-write-again) no client sends it again by itself

Request body\: JSON [`Move`](#shape-move)

Parameters of backups.move

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. Required on a write by a signed-in session; a write with no principal may omit it. A request authenticated by anything but a session must omit it. A malformed value, or one naming another account, is refused account\_mismatch. |

Answers of backups.move

| Status | Answer |
| --- | --- |
| 204 No Content | no body |

Errors of backups.move

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`bad_body`](#errors), [`invalid_body`](#errors), [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`backup_unknown`](#errors), [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`backup_running`](#errors), [`backup_folder_gone`](#errors), [`backup_folder_closed`](#errors), [`backup_newer`](#errors), [`backup_older`](#errors), [`backup_damaged`](#errors), [`backup_other_app`](#errors), [`wire_mismatch`](#errors), [`account_mismatch`](#errors) |
| 413 Request Entity Too Large | [`body_too_large`](#errors) |
| 415 Unsupported Media Type | [`unsupported_media_type`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`store_damaged`](#errors), [`store_unavailable`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

### `GET /api/backups/replaced` backups.replaced

Read the earlier states of the app

Answers what an update, a restore or a reset has replaced, until when it is kept, and whether this version can go back to it.

Access\: an API key with scope `settings`

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `settings` or `key` (HTTP bearer) with scope `settings`

Adapter\: `backupapi`

Answers of backups.replaced

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`Replaced`](#shape-replaced) |

Errors of backups.replaced

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`backup_unknown`](#errors), [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`backup_running`](#errors), [`backup_folder_gone`](#errors), [`backup_newer`](#errors), [`backup_older`](#errors), [`backup_damaged`](#errors), [`backup_other_app`](#errors), [`account_mismatch`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`store_damaged`](#errors), [`store_unavailable`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

### `POST /api/backups/restore` backups.restore

Bring a backup back

Replaces all data of the app with that of the backup. The app starts again for it. What was there before stays among the earlier states. The state of the backups says how it went, under the time that this call answers.

Access\: a signed-in session with scope `settings`, after a recent full sign-in, a person's own session and never an API key

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `settings`

Person only\: Reachable only by a person's own session, stepped up where the row requires recent authentication, or by the owner's admin principal; by an API key only where the row takes keys and the app lets this one do it.

Adapter\: `backupapi`

After a lost answer\: [`x-resend`](#sending-a-write-again) no client sends it again by itself

Request body\: JSON [`Restore`](#shape-restore)

Parameters of backups.restore

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. Required on a write by a signed-in session; a write with no principal may omit it. A request authenticated by anything but a session must omit it. A malformed value, or one naming another account, is refused account\_mismatch. |

Answers of backups.restore

| Status | Answer |
| --- | --- |
| 202 Accepted | JSON [`Asked`](#shape-asked) |

Errors of backups.restore

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`invalid_body`](#errors), [`bad_body`](#errors), [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_recent_auth_required`](#errors), [`person_required`](#errors), [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`backup_unknown`](#errors), [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`backup_folder_gone`](#errors), [`backup_running`](#errors), [`backup_not_agreed`](#errors), [`backup_newer`](#errors), [`backup_older`](#errors), [`backup_damaged`](#errors), [`backup_other_app`](#errors), [`backup_key_file_gone`](#errors), [`wire_mismatch`](#errors), [`account_mismatch`](#errors) |
| 413 Request Entity Too Large | [`body_too_large`](#errors) |
| 415 Unsupported Media Type | [`unsupported_media_type`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`store_damaged`](#errors), [`store_unavailable`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

### `GET /api/backups/runs` backups.runs

Read which backups there are

Answers each backup with when, why and by whom it was made, how much is in it, what is not, and whether this version can take it back. The newest is first.

Access\: an API key with scope `settings`

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `settings` or `key` (HTTP bearer) with scope `settings`

Adapter\: `backupapi`

Answers of backups.runs

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`Runs`](#shape-runs) |

Errors of backups.runs

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`backup_unknown`](#errors), [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`backup_folder_gone`](#errors), [`backup_running`](#errors), [`backup_newer`](#errors), [`backup_older`](#errors), [`backup_damaged`](#errors), [`backup_other_app`](#errors), [`account_mismatch`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`store_damaged`](#errors), [`store_unavailable`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

### `DELETE /api/backups/runs/{run}` backups.runs.delete

Delete a backup

Deletes a backup with all its files, for good.

Access\: a signed-in session with scope `settings`, after a recent full sign-in, a person's own session and never an API key

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `settings`

Person only\: Reachable only by a person's own session, stepped up where the row requires recent authentication, or by the owner's admin principal; by an API key only where the row takes keys and the app lets this one do it.

Adapter\: `backupapi`

After a lost answer\: [`x-resend`](#sending-a-write-again) no client sends it again by itself

Parameters of backups.runs.delete

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `run` | path | yes | string | `1` to `255` bytes | |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. Required on a write by a signed-in session; a write with no principal may omit it. A request authenticated by anything but a session must omit it. A malformed value, or one naming another account, is refused account\_mismatch. |

Answers of backups.runs.delete

| Status | Answer |
| --- | --- |
| 204 No Content | no body |

Errors of backups.runs.delete

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_recent_auth_required`](#errors), [`person_required`](#errors), [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`backup_unknown`](#errors), [`invalid_path`](#errors), [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`backup_running`](#errors), [`backup_folder_gone`](#errors), [`backup_newer`](#errors), [`backup_older`](#errors), [`backup_damaged`](#errors), [`backup_other_app`](#errors), [`wire_mismatch`](#errors), [`account_mismatch`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`store_damaged`](#errors), [`store_unavailable`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

### `POST /api/backups/settings` backups.settings

Bring back the settings of a backup alone

Begins to bring back the settings of a backup and answers the name of the attempt. Read that attempt until it has ended. The data of today stays, and the app goes on running. What belongs to this installation, such as its address, stays, and the values of the backup are offered. A backup has no secrets, so the attempt names those that a person has to type. It asks for the rights that bringing in a file of settings asks for.

Access\: a signed-in session with scope `settings`, after a recent full sign-in, a person's own session and never an API key

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `settings`

Person only\: Reachable only by a person's own session, stepped up where the row requires recent authentication, or by the owner's admin principal; by an API key only where the row takes keys and the app lets this one do it.

Adapter\: `backupapi`

After a lost answer\: [`x-resend`](#sending-a-write-again) no client sends it again by itself

Request body\: JSON [`SettingsOf`](#shape-settingsof)

Parameters of backups.settings

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. Required on a write by a signed-in session; a write with no principal may omit it. A request authenticated by anything but a session must omit it. A malformed value, or one naming another account, is refused account\_mismatch. |

Answers of backups.settings

| Status | Answer |
| --- | --- |
| 202 Accepted | JSON [`Attempt`](#shape-attempt) |

Errors of backups.settings

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`invalid_body`](#errors), [`bad_body`](#errors), [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`right_missing`](#errors), [`auth_recent_auth_required`](#errors), [`person_required`](#errors), [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`backup_unknown`](#errors), [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`backup_running`](#errors), [`backup_folder_gone`](#errors), [`backup_not_agreed`](#errors), [`backup_newer`](#errors), [`backup_damaged`](#errors), [`backup_other_app`](#errors), [`backup_older`](#errors), [`wire_mismatch`](#errors), [`account_mismatch`](#errors) |
| 413 Request Entity Too Large | [`body_too_large`](#errors) |
| 415 Unsupported Media Type | [`unsupported_media_type`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`store_damaged`](#errors), [`store_unavailable`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

### `GET /api/backups/setup/folders` backups.setup.folders

Read the folders to choose from during the setup

Answers the folders that can hold the backups, by name, whether each lies on the disk of the data, and which one is chosen.

Access\: an API key

Credentials\: `setup` (header `X-Auth-Setup-Token`)

Adapter\: `backupapi`

Answers of backups.setup.folders

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`Folders`](#shape-folders) |

Errors of backups.setup.folders

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`idempotency_key_unsupported`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 403 Forbidden | [`auth_setup_refused`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`auth_https_required`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`backup_unknown`](#errors), [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`backup_running`](#errors), [`backup_folder_gone`](#errors), [`backup_newer`](#errors), [`backup_older`](#errors), [`backup_damaged`](#errors), [`backup_other_app`](#errors), [`account_mismatch`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`store_damaged`](#errors), [`store_unavailable`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

### `POST /api/backups/setup/move` backups.setup.move

Choose the folder for the backups during the setup

Sends the backups to another folder from now on. Those that are there already stay where they are.

Access\: an API key

Credentials\: `setup` (header `X-Auth-Setup-Token`)

Adapter\: `backupapi`

After a lost answer\: [`x-resend`](#sending-a-write-again) no client sends it again by itself

Request body\: JSON [`Move`](#shape-move)

Parameters of backups.setup.move

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. Required on a write by a signed-in session; a write with no principal may omit it. A request authenticated by anything but a session must omit it. A malformed value, or one naming another account, is refused account\_mismatch. |

Answers of backups.setup.move

| Status | Answer |
| --- | --- |
| 204 No Content | no body |

Errors of backups.setup.move

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`bad_body`](#errors), [`invalid_body`](#errors), [`idempotency_key_unsupported`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 403 Forbidden | [`auth_setup_refused`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`auth_https_required`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`backup_unknown`](#errors), [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`backup_running`](#errors), [`backup_folder_gone`](#errors), [`backup_folder_closed`](#errors), [`backup_newer`](#errors), [`backup_older`](#errors), [`backup_damaged`](#errors), [`backup_other_app`](#errors), [`wire_mismatch`](#errors), [`account_mismatch`](#errors) |
| 413 Request Entity Too Large | [`body_too_large`](#errors) |
| 415 Unsupported Media Type | [`unsupported_media_type`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`store_damaged`](#errors), [`store_unavailable`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

### `POST /api/backups/setup/restore` backups.setup.restore

Bring a backup back during the setup

Replaces all data of the app with that of the backup. The app starts again for it. What was there before stays among the earlier states. The state of the backups says how it went, under the time that this call answers.

Access\: an API key

Credentials\: `setup` (header `X-Auth-Setup-Token`)

Adapter\: `backupapi`

After a lost answer\: [`x-resend`](#sending-a-write-again) no client sends it again by itself

Request body\: JSON [`Restore`](#shape-restore)

Parameters of backups.setup.restore

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. Required on a write by a signed-in session; a write with no principal may omit it. A request authenticated by anything but a session must omit it. A malformed value, or one naming another account, is refused account\_mismatch. |

Answers of backups.setup.restore

| Status | Answer |
| --- | --- |
| 202 Accepted | JSON [`Asked`](#shape-asked) |

Errors of backups.setup.restore

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`invalid_body`](#errors), [`bad_body`](#errors), [`idempotency_key_unsupported`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 403 Forbidden | [`auth_setup_refused`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`auth_https_required`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`backup_unknown`](#errors), [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`backup_folder_gone`](#errors), [`backup_running`](#errors), [`backup_not_agreed`](#errors), [`backup_newer`](#errors), [`backup_older`](#errors), [`backup_damaged`](#errors), [`backup_other_app`](#errors), [`backup_key_file_gone`](#errors), [`wire_mismatch`](#errors), [`account_mismatch`](#errors) |
| 413 Request Entity Too Large | [`body_too_large`](#errors) |
| 415 Unsupported Media Type | [`unsupported_media_type`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`store_damaged`](#errors), [`store_unavailable`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

### `GET /api/backups/setup/runs` backups.setup.runs

Read which backups there are during the setup

Answers each backup with when, why and by whom it was made, how much is in it, what is not, and whether this version can take it back. The newest is first.

Access\: an API key

Credentials\: `setup` (header `X-Auth-Setup-Token`)

Adapter\: `backupapi`

Answers of backups.setup.runs

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`Runs`](#shape-runs) |

Errors of backups.setup.runs

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`idempotency_key_unsupported`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 403 Forbidden | [`auth_setup_refused`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`auth_https_required`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`backup_unknown`](#errors), [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`backup_folder_gone`](#errors), [`backup_running`](#errors), [`backup_newer`](#errors), [`backup_older`](#errors), [`backup_damaged`](#errors), [`backup_other_app`](#errors), [`account_mismatch`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`store_damaged`](#errors), [`store_unavailable`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

### `GET /api/backups/setup/state` backups.setup.state

Read how the backups stand during the setup

Answers when the last good one was made, whether one is being made, what is wrong, how many of each thing there are now, in which time zone the hour of the nightly one is, and how the last way back went.

Access\: an API key

Credentials\: `setup` (header `X-Auth-Setup-Token`)

Adapter\: `backupapi`

Answers of backups.setup.state

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`BackupState`](#shape-backupstate) |

Errors of backups.setup.state

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`idempotency_key_unsupported`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 403 Forbidden | [`auth_setup_refused`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`auth_https_required`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`backup_unknown`](#errors), [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`backup_running`](#errors), [`backup_folder_gone`](#errors), [`backup_newer`](#errors), [`backup_older`](#errors), [`backup_damaged`](#errors), [`backup_other_app`](#errors), [`account_mismatch`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`store_damaged`](#errors), [`store_unavailable`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

### `GET /api/backups/state` backups.state

Read how the backups stand

Answers when the last good one was made, whether one is being made, what is wrong, how many of each thing there are now, in which time zone the hour of the nightly one is, and how the last way back went.

Access\: an API key with scope `settings`

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `settings` or `key` (HTTP bearer) with scope `settings`

Adapter\: `backupapi`

Answers of backups.state

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`BackupState`](#shape-backupstate) |

Errors of backups.state

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`backup_unknown`](#errors), [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`backup_running`](#errors), [`backup_folder_gone`](#errors), [`backup_newer`](#errors), [`backup_older`](#errors), [`backup_damaged`](#errors), [`backup_other_app`](#errors), [`account_mismatch`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`store_damaged`](#errors), [`store_unavailable`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

### `POST /api/backups/withdraw` backups.withdraw

Take back what waits for the restart

Takes back a wish for a backup or an earlier state that waits because the app has not started again. It names the one it means, and is refused when that one does not wait any more.

Access\: a signed-in session with scope `settings`, after a recent full sign-in, a person's own session and never an API key

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `settings`

Person only\: Reachable only by a person's own session, stepped up where the row requires recent authentication, or by the owner's admin principal; by an API key only where the row takes keys and the app lets this one do it.

Adapter\: `backupapi`

After a lost answer\: [`x-resend`](#sending-a-write-again) no client sends it again by itself

Request body\: JSON [`Withdraw`](#shape-withdraw)

Parameters of backups.withdraw

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. Required on a write by a signed-in session; a write with no principal may omit it. A request authenticated by anything but a session must omit it. A malformed value, or one naming another account, is refused account\_mismatch. |

Answers of backups.withdraw

| Status | Answer |
| --- | --- |
| 204 No Content | no body |

Errors of backups.withdraw

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`bad_body`](#errors), [`invalid_body`](#errors), [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_recent_auth_required`](#errors), [`person_required`](#errors), [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`backup_unknown`](#errors), [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`backup_running`](#errors), [`backup_folder_gone`](#errors), [`backup_newer`](#errors), [`backup_older`](#errors), [`backup_damaged`](#errors), [`backup_other_app`](#errors), [`wire_mismatch`](#errors), [`account_mismatch`](#errors) |
| 413 Request Entity Too Large | [`body_too_large`](#errors) |
| 415 Unsupported Media Type | [`unsupported_media_type`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`store_damaged`](#errors), [`store_unavailable`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

## Area `bootstrap`

What every web UI page reads first\: the owner's display settings, last-visit mark, the scan deadline and the public origin.

### `GET /api/bootstrap` bootstrap.get

What every page reads first

The display settings, the caller's last-visit mark, the scan deadline and the public origin. The answer's Link header names this API's OpenAPI document (rel="service-desc").

Access\: an API key with scope `view`

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `view` or `key` (HTTP bearer) with scope `view`

Answers of bootstrap.get

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`Bootstrap`](#shape-bootstrap) |

Errors of bootstrap.get

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`account_mismatch`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`store_unavailable`](#errors), [`store_damaged`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

## Area `copies`

Dismissing a copy's finding until SeaDex changes it, one copy or many, and showing a dismissed copy again.

### `POST /api/copies/{al_id}/{arr}/dismiss` copies.dismiss

Dismiss a copy's finding until SeaDex changes

Hides the copy's current finding until SeaDex's recommendation for it changes. release\_key is the copy's release\_key as read, 32 lowercase hexadecimal characters, else 400 invalid\_body with field code bad\_release\_key. A repeat with the stored key answers the stored dismissal and keeps its first at. 404 not\_found when no copy has the id and arr; 409 nothing\_to\_dismiss when the copy holds no finding; 409 finding\_changed when its release\_key is no longer the one sent. Alerts for the copy still fire.

Access\: an API key with scope `triage`

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `triage` or `key` (HTTP bearer) with scope `triage`

After a lost answer\: [`x-resend`](#sending-a-write-again) no client sends it again by itself

Request body\: JSON [`DismissalSet`](#shape-dismissalset)

Parameters of copies.dismiss

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `al_id` | path | yes | integer | `1` to `2147483647` | |
| `arr` | path | yes | [`Arr`](#shape-arr) | | |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. Required on a write by a signed-in session; a write with no principal may omit it. A request authenticated by anything but a session must omit it. A malformed value, or one naming another account, is refused account\_mismatch. |

Answers of copies.dismiss

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`Dismissal`](#shape-dismissal) |

Errors of copies.dismiss

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`bad_release_key`](#errors), [`bad_body`](#errors), [`invalid_body`](#errors), [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors), [`invalid_path`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`nothing_to_dismiss`](#errors), [`finding_changed`](#errors), [`wire_mismatch`](#errors), [`account_mismatch`](#errors) |
| 412 Precondition Failed | [`stale_version`](#errors) |
| 413 Request Entity Too Large | [`body_too_large`](#errors) |
| 415 Unsupported Media Type | [`unsupported_media_type`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`store_unavailable`](#errors), [`store_damaged`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

### `POST /api/copies/dismiss-many` copies.dismiss\_many

Dismiss many copies

Dismisses 1 to 500 copies in one transaction and answers each item's outcome in body order\: dismissed, changed (its release\_key moved), nothing\_to\_dismiss or not\_found; skipped counts the items not dismissed. 400 duplicate\_item when a copy is listed twice; 400 invalid\_body when the body lists no item or more than 500, or a key that is not 32 lowercase hexadecimal characters (field code bad\_release\_key); each writes nothing.

Access\: an API key with scope `triage`

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `triage` or `key` (HTTP bearer) with scope `triage`

After a lost answer\: [`x-resend`](#sending-a-write-again) no client sends it again by itself

Request body\: JSON [`DismissalBulkSet`](#shape-dismissalbulkset)

Parameters of copies.dismiss\_many

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. Required on a write by a signed-in session; a write with no principal may omit it. A request authenticated by anything but a session must omit it. A malformed value, or one naming another account, is refused account\_mismatch. |

Answers of copies.dismiss\_many

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`DismissalBulkResult`](#shape-dismissalbulkresult) |

Errors of copies.dismiss\_many

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`duplicate_item`](#errors), [`bad_release_key`](#errors), [`bad_body`](#errors), [`invalid_body`](#errors), [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`wire_mismatch`](#errors), [`account_mismatch`](#errors) |
| 413 Request Entity Too Large | [`body_too_large`](#errors) |
| 415 Unsupported Media Type | [`unsupported_media_type`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`store_unavailable`](#errors), [`store_damaged`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

### `POST /api/copies/{al_id}/{arr}/restore` copies.restore

Show a dismissed copy again

Deletes the copy's dismissal. 204 whether or not it had one.

Access\: an API key with scope `triage`

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `triage` or `key` (HTTP bearer) with scope `triage`

After a lost answer\: [`x-resend`](#sending-a-write-again) no client sends it again by itself

Parameters of copies.restore

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `al_id` | path | yes | integer | `1` to `2147483647` | |
| `arr` | path | yes | [`Arr`](#shape-arr) | | |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. Required on a write by a signed-in session; a write with no principal may omit it. A request authenticated by anything but a session must omit it. A malformed value, or one naming another account, is refused account\_mismatch. |

Answers of copies.restore

| Status | Answer |
| --- | --- |
| 204 No Content | no body |

Errors of copies.restore

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`invalid_path`](#errors), [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`wire_mismatch`](#errors), [`account_mismatch`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`store_unavailable`](#errors), [`store_damaged`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

### `POST /api/copies/restore-many` copies.restore\_many

Show many copies again

Deletes the dismissals of 1 to 500 copies in one transaction and answers each item's outcome in body order\: restored, or not\_found when the copy had none; skipped counts the not\_found items. 400 duplicate\_item when a copy is listed twice, which writes nothing.

Access\: an API key with scope `triage`

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `triage` or `key` (HTTP bearer) with scope `triage`

After a lost answer\: [`x-resend`](#sending-a-write-again) no client sends it again by itself

Request body\: JSON [`DismissalBulkClear`](#shape-dismissalbulkclear)

Parameters of copies.restore\_many

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. Required on a write by a signed-in session; a write with no principal may omit it. A request authenticated by anything but a session must omit it. A malformed value, or one naming another account, is refused account\_mismatch. |

Answers of copies.restore\_many

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`DismissalBulkResult`](#shape-dismissalbulkresult) |

Errors of copies.restore\_many

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`duplicate_item`](#errors), [`bad_body`](#errors), [`invalid_body`](#errors), [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`wire_mismatch`](#errors), [`account_mismatch`](#errors) |
| 413 Request Entity Too Large | [`body_too_large`](#errors) |
| 415 Unsupported Media Type | [`unsupported_media_type`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`store_unavailable`](#errors), [`store_damaged`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

## Area `document`

The API's own description\: its version, its OpenAPI document, its reference page and its API catalog.

### `GET /.well-known/api-catalog` document.api\_catalog

Read the API catalog

Answers the RFC 9727 API catalog, which links this API's document and reference.

Access\: public\: no credential

Adapter\: `document`

Answers of document.api\_catalog

| Status | Answer |
| --- | --- |
| 200 OK | bytes of `application/linkset+json` |

Errors of document.api\_catalog

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`idempotency_key_unsupported`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 403 Forbidden | [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`auth_https_required`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 426 Upgrade Required | [`http11_required`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |

### `GET /api/openapi.json` document.get

Read the API document

Answers this API's committed OpenAPI document.

Access\: public\: no credential

Adapter\: `document`

Answers of document.get

| Status | Answer |
| --- | --- |
| 200 OK | JSON any JSON value |

Errors of document.get

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`idempotency_key_unsupported`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 403 Forbidden | [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`auth_https_required`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 426 Upgrade Required | [`http11_required`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |

### `GET /api/reference` document.reference

Read the API reference

Answers the reference page rendered from this API's OpenAPI document.

Access\: public\: no credential

Adapter\: `document`

Answers of document.reference

| Status | Answer |
| --- | --- |
| 200 OK | bytes of `text/html` |

Errors of document.reference

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`idempotency_key_unsupported`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 403 Forbidden | [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`auth_https_required`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 426 Upgrade Required | [`http11_required`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |

### `GET /api/version` document.version

Read the API version

Answers the API's version, which every other answer carries as `Wire-Version`. A program asks here before its first write, and stops when it does not fit\: it fits when the first numbers are the same and the server's second number is not lower.

Access\: public\: no credential

Adapter\: `document`

Answers of document.version

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`VersionAnswer`](#shape-versionanswer) |

Errors of document.version

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`idempotency_key_unsupported`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 403 Forbidden | [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`auth_https_required`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |

## Area `entries`

One AniList entry with its copies, their whole history of grabs, a re-check of that entry, a read-only check of its copies against their arrs, and leaving the entry out of the Library and the alerts.

### `GET /api/entries/{al_id}` entries.get

One AniList entry

The entry's copies (hidden ones included), dismissals, SeaDex record, mapping, arr items, override and each copy's grabs of the last week. It asks no arr. 404 not\_found when nothing the store holds names the id.

Access\: an API key with scope `view`

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `view` or `key` (HTTP bearer) with scope `view`

Parameters of entries.get

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `al_id` | path | yes | integer | `1` to `2147483647` | |

Answers of entries.get

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`Entry`](#shape-entry) |

Errors of entries.get

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors), [`invalid_path`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`account_mismatch`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`store_unavailable`](#errors), [`store_damaged`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

### `GET /api/entries/{al_id}/grabs` entries.grabs

Every grab of one entry

Each copy's grabs, newest first\: every one its arr's history knows of the title. Each read asks the entry's arrs, both at once and for at most 10 seconds. history\_unavailable says that the arr did not answer, so the list holds the last week's as the app last read them. 404 not\_found when nothing the store holds names the id.

Access\: an API key with scope `view`

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `view` or `key` (HTTP bearer) with scope `view`

Parameters of entries.grabs

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `al_id` | path | yes | integer | `1` to `2147483647` | |

Answers of entries.grabs

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`EntryGrabs`](#shape-entrygrabs) |

Errors of entries.grabs

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors), [`invalid_path`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`account_mismatch`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`store_unavailable`](#errors), [`store_damaged`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

### `POST /api/entries/{al_id}/ignore` entries.ignore

Ignore an entry

Adds the AniList id to the ignore list of the settings' filters and judges every copy anew in the same step; changed counts the copies that have another state now. The Library and Overview leave the entry's copies out when they read the list, and its alerts stop from the next pass. A repeat changes nothing. 400 invalid\_body when the list already holds 512 ids.

Access\: an API key with scope `triage`

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `triage` or `key` (HTTP bearer) with scope `triage`

After a lost answer\: [`x-resend`](#sending-a-write-again) no client sends it again by itself

Parameters of entries.ignore

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `al_id` | path | yes | integer | `1` to `2147483647` | |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. Required on a write by a signed-in session; a write with no principal may omit it. A request authenticated by anything but a session must omit it. A malformed value, or one naming another account, is refused account\_mismatch. |

Answers of entries.ignore

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`IgnoreSaved`](#shape-ignoresaved) |

Errors of entries.ignore

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`invalid_body`](#errors), [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`invalid_path`](#errors), [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`wire_mismatch`](#errors), [`account_mismatch`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`store_unavailable`](#errors), [`store_damaged`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

### `POST /api/entries/{al_id}/recheck` entries.recheck

Re-check one entry

Queues a pass of kind entry and answers 202\: the entry's SeaDex record and arr items read fresh, and its copies and every other copy naming a re-read item judged again; an item the arr no longer has is deleted with every copy naming it and their dismissals. 409 job\_running, with no pass in the body and nothing queued, while a re-check of the same entry or a full check is queued or running; GET /api/status's work names it. 404 not\_found when nothing the store holds names the id; 503 queue\_full when the queue is full.

Access\: an API key with scope `triage`

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `triage` or `key` (HTTP bearer) with scope `triage`

After a lost answer\: [`x-resend`](#sending-a-write-again) no client sends it again by itself

Parameters of entries.recheck

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `al_id` | path | yes | integer | `1` to `2147483647` | |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. Required on a write by a signed-in session; a write with no principal may omit it. A request authenticated by anything but a session must omit it. A malformed value, or one naming another account, is refused account\_mismatch. |

Answers of entries.recheck

| Status | Answer |
| --- | --- |
| 202 Accepted | JSON [`PassStarted`](#shape-passstarted) |

Errors of entries.recheck

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors), [`pass_not_found`](#errors), [`invalid_path`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`job_running`](#errors), [`pass_publishing`](#errors), [`wire_mismatch`](#errors), [`account_mismatch`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`queue_full`](#errors), [`store_unavailable`](#errors), [`store_damaged`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

### `POST /api/entries/{al_id}/unignore` entries.unignore

Unignore an entry

Removes the AniList id from the ignore list of the settings' filters and judges every copy anew in the same step; changed counts the copies that have another state now. The Library and Overview show the entry's copies again when they read the list, and its alerts return from the next pass. A repeat changes nothing.

Access\: an API key with scope `triage`

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `triage` or `key` (HTTP bearer) with scope `triage`

After a lost answer\: [`x-resend`](#sending-a-write-again) no client sends it again by itself

Parameters of entries.unignore

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `al_id` | path | yes | integer | `1` to `2147483647` | |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. Required on a write by a signed-in session; a write with no principal may omit it. A request authenticated by anything but a session must omit it. A malformed value, or one naming another account, is refused account\_mismatch. |

Answers of entries.unignore

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`IgnoreSaved`](#shape-ignoresaved) |

Errors of entries.unignore

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`invalid_path`](#errors), [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`wire_mismatch`](#errors), [`account_mismatch`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`store_unavailable`](#errors), [`store_damaged`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

### `POST /api/entries/{al_id}/verify` entries.verify

Check an entry's copies against their arrs

Reads each copy's arr item by id with its files, and a Sonarr series' episode list, one copy at a time with 10 seconds each, and answers per copy\: same, updated with what the arr returned, gone when the arr no longer has the item, or error with the arr failure. It writes nothing and sends the arrs only reads; every call reads the arrs again. When any copy answers updated or gone it queues the entry's re-check, which writes what changed; while a re-check of the entry or a full check is queued or running nothing new is queued; a queued one reads the arrs after this check, and opening the entry again once a running one ends queues the re-check. 404 not\_found when nothing the store holds names the id; 503 queue\_full when the re-check cannot be queued.

Access\: an API key with scope `triage`

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `triage` or `key` (HTTP bearer) with scope `triage`

After a lost answer\: [`x-resend`](#sending-a-write-again) no client sends it again by itself

Parameters of entries.verify

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `al_id` | path | yes | integer | `1` to `2147483647` | |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. Required on a write by a signed-in session; a write with no principal may omit it. A request authenticated by anything but a session must omit it. A malformed value, or one naming another account, is refused account\_mismatch. |

Answers of entries.verify

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`EntryChecked`](#shape-entrychecked) |

Errors of entries.verify

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors), [`pass_not_found`](#errors), [`invalid_path`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`job_running`](#errors), [`pass_publishing`](#errors), [`wire_mismatch`](#errors), [`account_mismatch`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`store_unavailable`](#errors), [`store_damaged`](#errors), [`queue_full`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

## Area `feed`

The Torznab feed's current snapshot.

### `GET /api/feed` feed.get

The feed snapshot

What the Torznab feed serves now\: each scope's setup and served item count, and the publish that built it.

Access\: an API key with scope `view`

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `view` or `key` (HTTP bearer) with scope `view`

Answers of feed.get

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`Feed`](#shape-feed) |

Errors of feed.get

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`account_mismatch`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`store_unavailable`](#errors), [`store_damaged`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

## Area `feed_keys`

The keys the arrs read the Torznab feed with\: listing, creating, renaming and deleting them. A feed key is not an API key.

### `GET /api/feed/keys/all` feed\_keys.all

The feed keys

Each feed key's name, display prefix and suffix, and when it was created, last used and revoked. A key never crosses.

Access\: an API key with scope `connections`

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `connections` or `key` (HTTP bearer) with scope `connections`

Answers of feed\_keys.all

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`FeedKeys`](#shape-feedkeys) |

Errors of feed\_keys.all

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`account_mismatch`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`store_unavailable`](#errors), [`store_damaged`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

### `POST /api/feed/keys` feed\_keys.create

Create a feed key

Mints a feed key named name, 1 to 64 bytes once trimmed, and answers it as GET /api/feed/keys/all lists it plus key, the key itself, which no later answer carries. 409 feed\_key\_name\_taken when another usable key has the name, ignoring case.

Access\: an API key with scope `connections`

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `connections` or `key` (HTTP bearer) with scope `connections`

Shown once\: the answer carries a secret shown once, which no later call answers again

After a lost answer\: [`x-resend`](#sending-a-write-again) no client sends it again by itself

Request body\: JSON [`FeedKeyName`](#shape-feedkeyname)

Parameters of feed\_keys.create

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. Required on a write by a signed-in session; a write with no principal may omit it. A request authenticated by anything but a session must omit it. A malformed value, or one naming another account, is refused account\_mismatch. |

Answers of feed\_keys.create

| Status | Answer |
| --- | --- |
| 201 Created | JSON [`FeedKeyCreated`](#shape-feedkeycreated) |

Errors of feed\_keys.create

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`feed_key_invalid`](#errors), [`bad_body`](#errors), [`invalid_body`](#errors), [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`feed_key_name_taken`](#errors), [`wire_mismatch`](#errors), [`account_mismatch`](#errors) |
| 413 Request Entity Too Large | [`body_too_large`](#errors) |
| 415 Unsupported Media Type | [`unsupported_media_type`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`store_unavailable`](#errors), [`store_damaged`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

### `DELETE /api/feed/keys/{id}` feed\_keys.delete

Revoke a feed key

Revokes the key and answers it with revoked\_at; the feed refuses it from its next request. A repeat answers the first revocation. 404 not\_found for an unknown id.

Access\: an API key with scope `connections`

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `connections` or `key` (HTTP bearer) with scope `connections`

After a lost answer\: [`x-resend`](#sending-a-write-again) no client sends it again by itself

Parameters of feed\_keys.delete

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `id` | path | yes | integer | `1` to `9007199254740991` | |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. Required on a write by a signed-in session; a write with no principal may omit it. A request authenticated by anything but a session must omit it. A malformed value, or one naming another account, is refused account\_mismatch. |

Answers of feed\_keys.delete

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`FeedKey`](#shape-feedkey) |

Errors of feed\_keys.delete

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`feed_key_invalid`](#errors), [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors), [`invalid_path`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`feed_key_name_taken`](#errors), [`wire_mismatch`](#errors), [`account_mismatch`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`store_unavailable`](#errors), [`store_damaged`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

### `POST /api/feed/keys/{id}/rename` feed\_keys.rename

Rename a feed key

Sets the key's name, 1 to 64 bytes once trimmed, and answers the key. The key itself is unchanged. 409 feed\_key\_name\_taken when another usable key has the name, ignoring case; 404 not\_found for an unknown id.

Access\: an API key with scope `connections`

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `connections` or `key` (HTTP bearer) with scope `connections`

After a lost answer\: [`x-resend`](#sending-a-write-again) no client sends it again by itself

Request body\: JSON [`FeedKeyName`](#shape-feedkeyname)

Parameters of feed\_keys.rename

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `id` | path | yes | integer | `1` to `9007199254740991` | |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. Required on a write by a signed-in session; a write with no principal may omit it. A request authenticated by anything but a session must omit it. A malformed value, or one naming another account, is refused account\_mismatch. |

Answers of feed\_keys.rename

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`FeedKey`](#shape-feedkey) |

Errors of feed\_keys.rename

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`feed_key_invalid`](#errors), [`bad_body`](#errors), [`invalid_body`](#errors), [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors), [`invalid_path`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`feed_key_name_taken`](#errors), [`wire_mismatch`](#errors), [`account_mismatch`](#errors) |
| 413 Request Entity Too Large | [`body_too_large`](#errors) |
| 415 Unsupported Media Type | [`unsupported_media_type`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`store_unavailable`](#errors), [`store_damaged`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

## Area `findings`

One finding an alert told of, by the id the alert carries.

### `GET /api/findings/{finding}` findings.get

One finding an alert told of

The finding whose id the alert and its series carry as the label finding\: what SeaDex recommends, why, the links, and when the alert started, as they were then, with resolved\_at once it has ended. 404 not\_found for an unknown id and for a finding that was there at the first check, which no alert tells of.

Access\: an API key with scope `view`

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `view` or `key` (HTTP bearer) with scope `view`

Parameters of findings.get

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `finding` | path | yes | string | exactly `12` bytes | |

Answers of findings.get

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`Finding`](#shape-finding) |

Errors of findings.get

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors), [`invalid_path`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`account_mismatch`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`store_unavailable`](#errors), [`store_damaged`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

## Area `last_seen`

The last-visit mark the library's new and changed filters count from, and undoing the last Mark all seen.

### `POST /api/me/last-seen/mark` last\_seen.mark

Mark everything seen up to a cursor

seq is the tab's view cursor, the smallest seq among the full reads it shows. Stores min(seq, head) when that is above the stored mark and answers the stored mark; a cursor at or below it changes nothing. seq must be an integer from 0 to 2^53-1, else 400 invalid\_body.

Access\: a signed-in session with scope `view`, a person's own session and never an API key

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `view`

Person only\: Reachable only by a person's own session, stepped up where the row requires recent authentication, or by the owner's admin principal; by an API key only where the row takes keys and the app lets this one do it.

After a lost answer\: [`x-resend`](#sending-a-write-again) no client sends it again by itself

Request body\: JSON [`LastSeenSet`](#shape-lastseenset)

Parameters of last\_seen.mark

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. Required on a write by a signed-in session; a write with no principal may omit it. A request authenticated by anything but a session must omit it. A malformed value, or one naming another account, is refused account\_mismatch. |

Answers of last\_seen.mark

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`LastSeen`](#shape-lastseen) |

Errors of last\_seen.mark

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`bad_body`](#errors), [`invalid_body`](#errors), [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`person_required`](#errors), [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`wire_mismatch`](#errors), [`account_mismatch`](#errors) |
| 413 Request Entity Too Large | [`body_too_large`](#errors) |
| 415 Unsupported Media Type | [`unsupported_media_type`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`store_unavailable`](#errors), [`store_damaged`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

### `POST /api/me/last-seen/undo` last\_seen.undo

Undo a Mark all seen

Puts back the mark the last Mark all seen replaced while the stored mark's seq is undo\_of, the seq that mark answered, and answers the restored mark. 412 stale\_version once it ran or another tab marked since.

Access\: a signed-in session with scope `view`, a person's own session and never an API key

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `view`

Person only\: Reachable only by a person's own session, stepped up where the row requires recent authentication, or by the owner's admin principal; by an API key only where the row takes keys and the app lets this one do it.

After a lost answer\: [`x-resend`](#sending-a-write-again) no client sends it again by itself

Request body\: JSON [`LastSeenUndo`](#shape-lastseenundo)

Parameters of last\_seen.undo

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. Required on a write by a signed-in session; a write with no principal may omit it. A request authenticated by anything but a session must omit it. A malformed value, or one naming another account, is refused account\_mismatch. |

Answers of last\_seen.undo

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`LastSeen`](#shape-lastseen) |

Errors of last\_seen.undo

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`bad_body`](#errors), [`invalid_body`](#errors), [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`person_required`](#errors), [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`nothing_to_dismiss`](#errors), [`finding_changed`](#errors), [`wire_mismatch`](#errors), [`account_mismatch`](#errors) |
| 412 Precondition Failed | [`stale_version`](#errors) |
| 413 Request Entity Too Large | [`body_too_large`](#errors) |
| 415 Unsupported Media Type | [`unsupported_media_type`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`store_unavailable`](#errors), [`store_damaged`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

## Area `library`

The copies seadex-scout judged against SeaDex, filtered and paged, their counts, and the same query exported as one file.

### `GET /api/library/counts` library.counts

The Library's counts

library.list's filters counted\: total, every copy the matcher does not hide; matched, the copies the query matches; and one count per value of each filter group, with that group's own filter set to the value.

Access\: an API key with scope `view`

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `view` or `key` (HTTP bearer) with scope `view`

Search\: [`q`](#searching-sorting-and-counting-a-list) finds words in `title`, `alt_titles`, `groups`

Parameters of library.counts

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `q` | query | no | string | `1` to `256` bytes | |
| `alt` | query | no | [`Flag`](#shape-flag) | | |
| `special` | query | no | [`Flag`](#shape-flag) | | |
| `monitored` | query | no | [`Flag`](#shape-flag) | | |
| `ignored` | query | no | [`Only`](#shape-only) | | |
| `dismissed` | query | no | [`Only`](#shape-only) | | |
| `hidden` | query | no | [`Only`](#shape-only) | | |
| `changes` | query | no | integer | `0` to `9007199254740991` | |
| `need` | query | no | array of [`NeedFilter`](#shape-needfilter) | `1` to `5` items; unique items; one name=value per element | |
| `seen` | query | no | array of [`SeenFilter`](#shape-seenfilter) | `1` to `6` items; unique items; one name=value per element | |
| `arr` | query | no | array of [`Arr`](#shape-arr) | `1` to `2` items; unique items; one name=value per element | |
| `verdict` | query | no | array of [`Verdict`](#shape-verdict) | `1` to `9` items; unique items; one name=value per element | |
| `action` | query | no | array of [`Action`](#shape-action) | `1` to `10` items; unique items; one name=value per element | |

Answers of library.counts

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`LibraryCounts`](#shape-librarycounts) |

Errors of library.counts

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`bad_query`](#errors), [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`account_mismatch`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`store_unavailable`](#errors), [`store_damaged`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

### `GET /api/library/export` library.export

Export the Library's query as one file

Every copy library.list's filters and sort match, in its order, as one Markdown, CSV or JSON attachment by format; the JSON carries schema\_version. with\_hidden=1 adds the copies the matcher hides after them, each with its hidden\_reason.

Access\: an API key with scope `view`

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `view` or `key` (HTTP bearer) with scope `view`

Search\: [`q`](#searching-sorting-and-counting-a-list) finds words in `title`, `alt_titles`, `groups`

Parameters of library.export

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `sort` | query | no | [`LibrarySort`](#shape-librarysort) | | |
| `with_hidden` | query | no | [`Only`](#shape-only) | | |
| `format` | query | yes | [`ExportFormat`](#shape-exportformat) | | |
| `q` | query | no | string | `1` to `256` bytes | |
| `alt` | query | no | [`Flag`](#shape-flag) | | |
| `special` | query | no | [`Flag`](#shape-flag) | | |
| `monitored` | query | no | [`Flag`](#shape-flag) | | |
| `ignored` | query | no | [`Only`](#shape-only) | | |
| `dismissed` | query | no | [`Only`](#shape-only) | | |
| `hidden` | query | no | [`Only`](#shape-only) | | |
| `changes` | query | no | integer | `0` to `9007199254740991` | |
| `need` | query | no | array of [`NeedFilter`](#shape-needfilter) | `1` to `5` items; unique items; one name=value per element | |
| `seen` | query | no | array of [`SeenFilter`](#shape-seenfilter) | `1` to `6` items; unique items; one name=value per element | |
| `arr` | query | no | array of [`Arr`](#shape-arr) | `1` to `2` items; unique items; one name=value per element | |
| `verdict` | query | no | array of [`Verdict`](#shape-verdict) | `1` to `9` items; unique items; one name=value per element | |
| `action` | query | no | array of [`Action`](#shape-action) | `1` to `10` items; unique items; one name=value per element | |

Answers of library.export

| Status | Answer |
| --- | --- |
| 200 OK | JSON any JSON value or bytes of `text/csv` or bytes of `text/markdown` |

Errors of library.export

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`bad_query`](#errors), [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`account_mismatch`](#errors) |
| 426 Upgrade Required | [`http11_required`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`store_unavailable`](#errors), [`store_damaged`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

### `GET /api/library` library.list

The library

One page of the copies the query matches, in its order, each with its judgement, current grab, its dismissal while one is in force and whether it is new since the caller's mark. need, seen, arr, verdict and action are given once per value; alt absent reads the display settings. q also finds the copy whose AniList id it is. With q and no sort the rows come by rank\: an equal AniList id, then a title that begins with q, then other matches.

Access\: an API key with scope `view`

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `view` or `key` (HTTP bearer) with scope `view`

Search\: [`q`](#searching-sorting-and-counting-a-list) finds words in `title`, `alt_titles`, `groups`

Parameters of library.list

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `sort` | query | no | [`LibrarySort`](#shape-librarysort) | | |
| `q` | query | no | string | `1` to `256` bytes | |
| `alt` | query | no | [`Flag`](#shape-flag) | | |
| `special` | query | no | [`Flag`](#shape-flag) | | |
| `monitored` | query | no | [`Flag`](#shape-flag) | | |
| `ignored` | query | no | [`Only`](#shape-only) | | |
| `dismissed` | query | no | [`Only`](#shape-only) | | |
| `hidden` | query | no | [`Only`](#shape-only) | | |
| `changes` | query | no | integer | `0` to `9007199254740991` | |
| `need` | query | no | array of [`NeedFilter`](#shape-needfilter) | `1` to `5` items; unique items; one name=value per element | |
| `seen` | query | no | array of [`SeenFilter`](#shape-seenfilter) | `1` to `6` items; unique items; one name=value per element | |
| `arr` | query | no | array of [`Arr`](#shape-arr) | `1` to `2` items; unique items; one name=value per element | |
| `verdict` | query | no | array of [`Verdict`](#shape-verdict) | `1` to `9` items; unique items; one name=value per element | |
| `action` | query | no | array of [`Action`](#shape-action) | `1` to `10` items; unique items; one name=value per element | |
| `cursor` | query | no | string | at most `1416` bytes | |
| `limit` | query | no | integer | `1` to `200` | |

Answers of library.list

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`Library`](#shape-library) |

Errors of library.list

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`bad_query`](#errors), [`cursor_invalid`](#errors), [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`account_mismatch`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`store_unavailable`](#errors), [`store_damaged`](#errors), [`sealing_key_unavailable`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

## Area `lists`

Tells a page when a list it shows has changed, so that it reads the list again.

### `GET /api/lists/live` lists.live

Hear when a list changes

Says at which version each of the lists is\: when the stream opens, after each change, and at least every 15 seconds. A list shown at another version than the one said is read again. A list that is missing may not be read by the caller.

Access\: an API key with scope `view`, not counted as session activity

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `view` or `key` (HTTP bearer) with scope `view`

Parameters of lists.live

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `kind` | query | yes | array of string | `1` to `64` items; one name=value per element | |

Answers of lists.live

| Status | Answer |
| --- | --- |
| 200 OK | an event stream (`text/event-stream`) of the events below |

Events of lists.live

| Event | Data |
| --- | --- |
| `lists` | [`ListsWord`](#shape-listsword) |

Errors of lists.live

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`bad_query`](#errors), [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`account_mismatch`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors), [`held_limit`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 503 Service Unavailable | [`accounts_unavailable`](#errors) |

### `GET /api/lists/now` lists.now

Ask at which version lists are

Answers once what lists.live says, for a client that cannot hold a stream open.

Access\: an API key with scope `view`, not counted as session activity

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `view` or `key` (HTTP bearer) with scope `view`

Parameters of lists.now

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `kind` | query | yes | array of string | `1` to `64` items; one name=value per element | |

Answers of lists.now

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`ListsWord`](#shape-listsword) |

Errors of lists.now

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`bad_query`](#errors), [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`account_mismatch`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 503 Service Unavailable | [`accounts_unavailable`](#errors) |

## Area `overrides`

The mapping overrides\: listing, previewing, saving and removing one, and exporting or importing them as overrides.json.

### `GET /api/overrides/all` overrides.all

The mapping overrides

Every override by AniList id, with its mapping, version, tag and saved-at time.

Access\: an API key with scope `view`

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `view` or `key` (HTTP bearer) with scope `view`

Answers of overrides.all

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`Overrides`](#shape-overrides) |

Errors of overrides.all

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`account_mismatch`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`store_unavailable`](#errors), [`store_damaged`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

### `DELETE /api/overrides/{al_id}` overrides.delete

Remove an override

Removes the override at the tag If-Match names, else 412 stale\_version, and judges every copy again in the same transaction. 404 override\_not\_found when the id has no override.

Access\: an API key with scope `triage`

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `triage` or `key` (HTTP bearer) with scope `triage`

After a lost answer\: [`x-resend`](#sending-a-write-again) a client sends it again by itself, with the same tag, and `override_not_found` then means done

Parameters of overrides.delete

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `al_id` | path | yes | integer | `1` to `2147483647` | |
| `If-Match` | header | yes | string | | |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. Required on a write by a signed-in session; a write with no principal may omit it. A request authenticated by anything but a session must omit it. A malformed value, or one naming another account, is refused account\_mismatch. |

Answers of overrides.delete

| Status | Answer |
| --- | --- |
| 204 No Content | no body |

Errors of overrides.delete

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`overrides_invalid`](#errors), [`if_match_invalid`](#errors), [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`override_not_found`](#errors), [`invalid_path`](#errors), [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`wire_mismatch`](#errors), [`account_mismatch`](#errors) |
| 412 Precondition Failed | [`stale_version`](#errors) |
| 413 Request Entity Too Large | [`overrides_too_large`](#errors) |
| 428 Precondition Required | [`if_match_required`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`store_unavailable`](#errors), [`store_damaged`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

### `GET /api/overrides/export` overrides.export

Export the overrides as overrides.json

Every override in the overrides.json shape, by AniList id and one record per line, as an attachment named overrides.json. POST /api/overrides/import reads it back as the same set.

Access\: an API key with scope `view`

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `view` or `key` (HTTP bearer) with scope `view`

Answers of overrides.export

| Status | Answer |
| --- | --- |
| 200 OK | JSON any JSON value |

Errors of overrides.export

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`account_mismatch`](#errors) |
| 426 Upgrade Required | [`http11_required`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`store_unavailable`](#errors), [`store_damaged`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

### `POST /api/overrides/import` overrides.import

Import an overrides.json file

Judges every record of overrides, an overrides.json file of at most 4 MiB and 50000 records, then saves all of them or none, merging by AniList id, or with replace removing every override the file does not name. A record equal to the stored one keeps its version. Every copy is judged again in the same transaction. 400 overrides\_invalid lists each refused record as `overrides[i]`, its code saying what is wrong with it; 413 overrides\_too\_large over 4 MiB. dry\_run answers the counts and writes nothing.

Access\: an API key with scope `triage`

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `triage` or `key` (HTTP bearer) with scope `triage`

After a lost answer\: [`x-resend`](#sending-a-write-again) no client sends it again by itself

Request body\: JSON [`OverridesImport`](#shape-overridesimport)

Parameters of overrides.import

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. Required on a write by a signed-in session; a write with no principal may omit it. A request authenticated by anything but a session must omit it. A malformed value, or one naming another account, is refused account\_mismatch. |

Answers of overrides.import

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`OverridesImported`](#shape-overridesimported) |

Errors of overrides.import

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`overrides_invalid`](#errors), [`bad_body`](#errors), [`invalid_body`](#errors), [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`override_not_found`](#errors), [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`wire_mismatch`](#errors), [`account_mismatch`](#errors) |
| 412 Precondition Failed | [`stale_version`](#errors) |
| 413 Request Entity Too Large | [`overrides_too_large`](#errors), [`body_too_large`](#errors) |
| 415 Unsupported Media Type | [`unsupported_media_type`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`store_unavailable`](#errors), [`store_damaged`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

### `POST /api/overrides/{al_id}/preview` overrides.preview

Preview an override

Judges the entry's copies from the stored inputs twice, under the stored overrides and with record, a draft in the overrides.json shape naming the path's AniList id, in place of the entry's own, and answers each copy whose judgement the draft changes, before and after, and the tag a save names. It writes nothing. 400 overrides\_invalid lists each refused key under record, as a save does.

Access\: an API key with scope `view`

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `view` or `key` (HTTP bearer) with scope `view`

After a lost answer\: [`x-resend`](#sending-a-write-again) no client sends it again by itself

Request body\: JSON [`OverrideBody`](#shape-overridebody)

Parameters of overrides.preview

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `al_id` | path | yes | integer | `1` to `2147483647` | |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. Required on a write by a signed-in session; a write with no principal may omit it. A request authenticated by anything but a session must omit it. A malformed value, or one naming another account, is refused account\_mismatch. |

Answers of overrides.preview

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`OverridePreview`](#shape-overridepreview) |

Errors of overrides.preview

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`overrides_invalid`](#errors), [`bad_body`](#errors), [`invalid_body`](#errors), [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`override_not_found`](#errors), [`invalid_path`](#errors), [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`wire_mismatch`](#errors), [`account_mismatch`](#errors) |
| 412 Precondition Failed | [`stale_version`](#errors) |
| 413 Request Entity Too Large | [`overrides_too_large`](#errors), [`body_too_large`](#errors) |
| 415 Unsupported Media Type | [`unsupported_media_type`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`store_unavailable`](#errors), [`store_damaged`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

### `PUT /api/overrides/{al_id}` overrides.save

Save an override

Judges record, one override in the overrides.json shape naming the path's AniList id, by the mapping rules, and saves it with its version raised; If-Match names the tag it was read with, the preview's for a new override, else 412 stale\_version. Every copy is judged again in the same transaction; changed counts the copies that changed; a save that is sent again answers without it. 400 overrides\_invalid lists each refused key under record.

Access\: an API key with scope `triage`

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `triage` or `key` (HTTP bearer) with scope `triage`

After a lost answer\: [`x-resend`](#sending-a-write-again) a client sends it again by itself, with the same tag

Request body\: JSON [`OverrideBody`](#shape-overridebody)

Parameters of overrides.save

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `al_id` | path | yes | integer | `1` to `2147483647` | |
| `If-Match` | header | yes | string | | |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. Required on a write by a signed-in session; a write with no principal may omit it. A request authenticated by anything but a session must omit it. A malformed value, or one naming another account, is refused account\_mismatch. |

Answers of overrides.save

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`OverrideSaved`](#shape-overridesaved) |

Errors of overrides.save

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`overrides_invalid`](#errors), [`bad_body`](#errors), [`invalid_body`](#errors), [`if_match_invalid`](#errors), [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`override_not_found`](#errors), [`invalid_path`](#errors), [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`wire_mismatch`](#errors), [`account_mismatch`](#errors) |
| 412 Precondition Failed | [`stale_version`](#errors) |
| 413 Request Entity Too Large | [`overrides_too_large`](#errors), [`body_too_large`](#errors) |
| 415 Unsupported Media Type | [`unsupported_media_type`](#errors) |
| 428 Precondition Required | [`if_match_required`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`store_unavailable`](#errors), [`store_damaged`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

## Area `passes`

Starting and cancelling a check pass.

### `POST /api/passes/{id}/cancel` passes.cancel

Cancel a pass

A queued pass is taken off the queue and finishes cancelled without running (state dropped). A running pass stops at its next cancellation check, publishes nothing and finishes cancelled at the phase and step it reached (state stopping); a repeat before it finishes answers stopping again. The run row records who cancelled. No cancel waits on a write. 409 pass\_publishing while the pass publishes; 404 pass\_not\_found for a finished or unknown id, a dropped one included.

Access\: an API key with scope `triage`

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `triage` or `key` (HTTP bearer) with scope `triage`

After a lost answer\: [`x-resend`](#sending-a-write-again) no client sends it again by itself

Parameters of passes.cancel

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `id` | path | yes | integer | `1` to `9007199254740991` | |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. Required on a write by a signed-in session; a write with no principal may omit it. A request authenticated by anything but a session must omit it. A malformed value, or one naming another account, is refused account\_mismatch. |

Answers of passes.cancel

| Status | Answer |
| --- | --- |
| 202 Accepted | JSON [`PassCancelled`](#shape-passcancelled) |

Errors of passes.cancel

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`pass_not_found`](#errors), [`invalid_path`](#errors), [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`job_running`](#errors), [`pass_publishing`](#errors), [`wire_mismatch`](#errors), [`account_mismatch`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`queue_full`](#errors), [`store_unavailable`](#errors), [`store_damaged`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

### `POST /api/passes` passes.start

Start a pass

Queues a quick check (tick), full check (reconcile) or re-evaluate and answers 202. position counts the requests ahead of it. Progress arrives as run\_progress frames, which GET /api/status's work answers, and the start and the result as runs changes. 409 job\_running, with no pass in the body and nothing queued, while a pass of that kind or a full check is queued or running; GET /api/status's work names it. 503 queue\_full when the queue holds 16 requests.

Access\: an API key with scope `triage`

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `triage` or `key` (HTTP bearer) with scope `triage`

After a lost answer\: [`x-resend`](#sending-a-write-again) no client sends it again by itself

Request body\: JSON [`PassStart`](#shape-passstart)

Parameters of passes.start

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. Required on a write by a signed-in session; a write with no principal may omit it. A request authenticated by anything but a session must omit it. A malformed value, or one naming another account, is refused account\_mismatch. |

Answers of passes.start

| Status | Answer |
| --- | --- |
| 202 Accepted | JSON [`PassStarted`](#shape-passstarted) |

Errors of passes.start

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`bad_body`](#errors), [`invalid_body`](#errors), [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`pass_not_found`](#errors), [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`job_running`](#errors), [`pass_publishing`](#errors), [`wire_mismatch`](#errors), [`account_mismatch`](#errors) |
| 413 Request Entity Too Large | [`body_too_large`](#errors) |
| 415 Unsupported Media Type | [`unsupported_media_type`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`queue_full`](#errors), [`store_unavailable`](#errors), [`store_damaged`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

## Area `releases`

The releases the feed served, with each one's grab state, newest first, one page at a time.

### `GET /api/releases` releases.list

The releases the feed served

Feed items of the last 14 days with each copy they are for and that arr's current grab, newest first, one page at a time; total and offset are counted over the same filters. A copy is unknown while its arr has not answered. A status naming no grab state, not\_grabbed or unknown answers 400 bad\_query.

Access\: an API key with scope `view`

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `view` or `key` (HTTP bearer) with scope `view`

Search\: [`q`](#searching-sorting-and-counting-a-list) finds words in `title`

Parameters of releases.list

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `q` | query | no | string | `1` to `256` bytes | |
| `tracker` | query | no | [`TrackerFilter`](#shape-trackerfilter) | | |
| `library` | query | no | [`LibraryFilter`](#shape-libraryfilter) | | |
| `status` | query | no | array of [`ReleaseStatus`](#shape-releasestatus) | `1` to `11` items; unique items; one name=value per element | |
| `arr` | query | no | [`Arr`](#shape-arr) | | |
| `seadex` | query | no | [`SeaDexFilter`](#shape-seadexfilter) | | |
| `cursor` | query | no | string | at most `1416` bytes | |
| `limit` | query | no | integer | `1` to `200` | |

Answers of releases.list

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`Releases`](#shape-releases) |

Errors of releases.list

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`bad_query`](#errors), [`cursor_invalid`](#errors), [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`account_mismatch`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`store_unavailable`](#errors), [`store_damaged`](#errors), [`sealing_key_unavailable`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

## Area `settings`

The settings of the app\: each section by itself, their history, and all of them as one file.

### `GET /api/settings/backups` settings.backups.get

Read the settings Backups

Answers the section as it is, with the tag for its next save. Of each secret it says how it is, never what it is.

Access\: an API key with scope `view`

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `view` or `key` (HTTP bearer) with scope `view`

Adapter\: `settingsapi`

Answers of settings.backups.get

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`View_BackupSettings`](#shape-view_backupsettings) |

Errors of settings.backups.get

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`account_mismatch`](#errors) |
| 412 Precondition Failed | [`stale_version`](#errors) |
| 422 Unprocessable Entity | [`settings_file_foreign`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`secret_without_key`](#errors), [`store_damaged`](#errors), [`store_unavailable`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

### `PUT /api/settings/backups` settings.backups.save

Save the settings Backups

Saves the section whole and answers it as it is then. A secret that is left out or empty stays, and clear removes one.

Access\: an API key with scope `settings`

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `settings` or `key` (HTTP bearer) with scope `settings`

Person only\: Reachable only by a person's own session, stepped up where the row requires recent authentication, or by the owner's admin principal; by an API key only where the row takes keys and the app lets this one do it. Actions\: `keep_fewer_backups`.

Adapter\: `settingsapi`

After a lost answer\: [`x-resend`](#sending-a-write-again) a client sends it again by itself, with the same tag

Check\: [`settings.backups.save.check`](#post-apisettingsbackupscheck-settingsbackupssavecheck) takes the same request, changes nothing and says what this call would refuse; it warns with `save_deletes`

Request body\: JSON [`Save_BackupSettings_NoSecrets`](#shape-save_backupsettings_nosecrets)

Parameters of settings.backups.save

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `If-Match` | header | yes | string | | |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. Required on a write by a signed-in session; a write with no principal may omit it. A request authenticated by anything but a session must omit it. A malformed value, or one naming another account, is refused account\_mismatch. |

Answers of settings.backups.save

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`View_BackupSettings`](#shape-view_backupsettings) |

Reasons of settings.backups.save

| Code | Reasons |
| --- | --- |
| `right_missing` | , and reasons not listed here |

Errors of settings.backups.save

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`invalid_body`](#errors), [`bad_body`](#errors), [`if_match_invalid`](#errors), [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`right_missing`](#errors), [`person_required`](#errors), [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`auth_recent_auth_required`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`wire_mismatch`](#errors), [`account_mismatch`](#errors) |
| 412 Precondition Failed | [`stale_version`](#errors) |
| 413 Request Entity Too Large | [`body_too_large`](#errors) |
| 415 Unsupported Media Type | [`unsupported_media_type`](#errors) |
| 422 Unprocessable Entity | [`secret_in_the_open`](#errors), [`settings_file_foreign`](#errors) |
| 428 Precondition Required | [`if_match_required`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`secret_without_key`](#errors), [`store_damaged`](#errors), [`store_unavailable`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

### `POST /api/settings/backups/check` settings.backups.save.check

Check settings.backups.save

Takes what settings.backups.save takes and saves nothing. It answers which fields that call would refuse, which values cannot be chosen now, and what it warns of.

Access\: an API key with scope `settings`

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `settings` or `key` (HTTP bearer) with scope `settings`

Adapter\: `settingsapi`

After a lost answer\: [`x-resend`](#sending-a-write-again) no client sends it again by itself

Request body\: JSON [`Save_BackupSettings_NoSecrets`](#shape-save_backupsettings_nosecrets)

Parameters of settings.backups.save.check

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. Required on a write by a signed-in session; a write with no principal may omit it. A request authenticated by anything but a session must omit it. A malformed value, or one naming another account, is refused account\_mismatch. |

Answers of settings.backups.save.check

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`Checked`](#shape-checked) |

Reasons of settings.backups.save.check

| Code | Reasons |
| --- | --- |
| `right_missing` | , and reasons not listed here |

Errors of settings.backups.save.check

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`invalid_body`](#errors), [`bad_body`](#errors), [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`right_missing`](#errors), [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`wire_mismatch`](#errors), [`account_mismatch`](#errors) |
| 412 Precondition Failed | [`stale_version`](#errors) |
| 413 Request Entity Too Large | [`body_too_large`](#errors) |
| 415 Unsupported Media Type | [`unsupported_media_type`](#errors) |
| 422 Unprocessable Entity | [`secret_in_the_open`](#errors), [`settings_file_foreign`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`secret_without_key`](#errors), [`store_damaged`](#errors), [`store_unavailable`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

### `GET /api/settings/changes` settings.changes

Page through the history of the settings

Answers who changed which fields and when, newest first. It never has a value. It holds the last 1,000 changes, and only those of sections that the caller may read.

Access\: an API key with scope `settings`

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `settings` or `key` (HTTP bearer) with scope `settings`

Adapter\: `settingsapi`

Parameters of settings.changes

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `cursor` | query | no | string | at most `1416` bytes | |
| `limit` | query | no | integer | `1` to `200` | |

Answers of settings.changes

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`List_Change`](#shape-list_change) |

Errors of settings.changes

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`bad_query`](#errors), [`cursor_invalid`](#errors), [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`account_mismatch`](#errors) |
| 412 Precondition Failed | [`stale_version`](#errors) |
| 422 Unprocessable Entity | [`settings_file_foreign`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`secret_without_key`](#errors), [`store_damaged`](#errors), [`store_unavailable`](#errors), [`sealing_key_unavailable`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

### `GET /api/settings/checks` settings.checks.get

Read the settings Checks

Answers the section as it is, with the tag for its next save. Of each secret it says how it is, never what it is.

Access\: an API key with scope `settings`

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `settings` or `key` (HTTP bearer) with scope `settings`

Adapter\: `settingsapi`

Answers of settings.checks.get

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`View_Checks`](#shape-view_checks) |

Errors of settings.checks.get

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`account_mismatch`](#errors) |
| 412 Precondition Failed | [`stale_version`](#errors) |
| 422 Unprocessable Entity | [`settings_file_foreign`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`secret_without_key`](#errors), [`store_damaged`](#errors), [`store_unavailable`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

### `PUT /api/settings/checks` settings.checks.save

Save the settings Checks

Saves the section whole and answers it as it is then. A secret that is left out or empty stays, and clear removes one.

Access\: an API key with scope `settings`

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `settings` or `key` (HTTP bearer) with scope `settings`

Person only\: Reachable only by a person's own session, stepped up where the row requires recent authentication, or by the owner's admin principal; by an API key only where the row takes keys and the app lets this one do it. Actions\: `keep_checks_shorter`.

Adapter\: `settingsapi`

After a lost answer\: [`x-resend`](#sending-a-write-again) a client sends it again by itself, with the same tag

Check\: [`settings.checks.save.check`](#post-apisettingscheckscheck-settingscheckssavecheck) takes the same request, changes nothing and says what this call would refuse; it warns with `save_deletes`

Request body\: JSON [`Save_Checks_NoSecrets`](#shape-save_checks_nosecrets)

Parameters of settings.checks.save

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `If-Match` | header | yes | string | | |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. Required on a write by a signed-in session; a write with no principal may omit it. A request authenticated by anything but a session must omit it. A malformed value, or one naming another account, is refused account\_mismatch. |

Answers of settings.checks.save

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`View_Checks`](#shape-view_checks) |

Errors of settings.checks.save

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`invalid_body`](#errors), [`bad_body`](#errors), [`if_match_invalid`](#errors), [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`person_required`](#errors), [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`auth_recent_auth_required`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`wire_mismatch`](#errors), [`account_mismatch`](#errors) |
| 412 Precondition Failed | [`stale_version`](#errors) |
| 413 Request Entity Too Large | [`body_too_large`](#errors) |
| 415 Unsupported Media Type | [`unsupported_media_type`](#errors) |
| 422 Unprocessable Entity | [`secret_in_the_open`](#errors), [`settings_file_foreign`](#errors) |
| 428 Precondition Required | [`if_match_required`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`secret_without_key`](#errors), [`store_damaged`](#errors), [`store_unavailable`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

### `POST /api/settings/checks/check` settings.checks.save.check

Check settings.checks.save

Takes what settings.checks.save takes and saves nothing. It answers which fields that call would refuse, which values cannot be chosen now, and what it warns of.

Access\: an API key with scope `settings`

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `settings` or `key` (HTTP bearer) with scope `settings`

Adapter\: `settingsapi`

After a lost answer\: [`x-resend`](#sending-a-write-again) no client sends it again by itself

Request body\: JSON [`Save_Checks_NoSecrets`](#shape-save_checks_nosecrets)

Parameters of settings.checks.save.check

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. Required on a write by a signed-in session; a write with no principal may omit it. A request authenticated by anything but a session must omit it. A malformed value, or one naming another account, is refused account\_mismatch. |

Answers of settings.checks.save.check

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`Checked`](#shape-checked) |

Errors of settings.checks.save.check

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`invalid_body`](#errors), [`bad_body`](#errors), [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`wire_mismatch`](#errors), [`account_mismatch`](#errors) |
| 412 Precondition Failed | [`stale_version`](#errors) |
| 413 Request Entity Too Large | [`body_too_large`](#errors) |
| 415 Unsupported Media Type | [`unsupported_media_type`](#errors) |
| 422 Unprocessable Entity | [`secret_in_the_open`](#errors), [`settings_file_foreign`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`secret_without_key`](#errors), [`store_damaged`](#errors), [`store_unavailable`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

### `POST /api/settings/confirm` settings.confirm

Say that the settings are right

The app may go by its settings from now on. Where its data is older than its settings, and after a restore, the way back to an earlier state, a file or a new version has changed what it goes by, it deletes, trusts, shares and starts nothing by them until somebody has looked at them. Whoever says it needs what a save of every section needs, since a start value can delete as well. If-Match has the tag of the list of the sections. Read that list first and the values after it, and show them, also after stale\_version\: then nobody says yes to a value they have not seen. Once more changes nothing.

Access\: an API key with scope `settings`

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `settings` or `key` (HTTP bearer) with scope `settings`

Person only\: Reachable only by a person's own session, stepped up where the row requires recent authentication, or by the owner's admin principal; by an API key only where the row takes keys and the app lets this one do it. Actions\: `keep_checks_shorter`, `keep_fewer_backups`.

Adapter\: `settingsapi`

After a lost answer\: [`x-resend`](#sending-a-write-again) no client sends it again by itself

Parameters of settings.confirm

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `If-Match` | header | yes | string | | |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. Required on a write by a signed-in session; a write with no principal may omit it. A request authenticated by anything but a session must omit it. A malformed value, or one naming another account, is refused account\_mismatch. |

Answers of settings.confirm

| Status | Answer |
| --- | --- |
| 204 No Content | no body |

Reasons of settings.confirm

| Code | Reasons |
| --- | --- |
| `right_missing` | , and reasons not listed here |

Errors of settings.confirm

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`if_match_invalid`](#errors), [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`right_missing`](#errors), [`person_required`](#errors), [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`auth_recent_auth_required`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`wire_mismatch`](#errors), [`account_mismatch`](#errors) |
| 412 Precondition Failed | [`stale_version`](#errors) |
| 422 Unprocessable Entity | [`settings_file_foreign`](#errors) |
| 428 Precondition Required | [`if_match_required`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`secret_without_key`](#errors), [`store_damaged`](#errors), [`store_unavailable`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

### `GET /api/settings/display` settings.display.get

Read the settings Display

Answers the section as it is, with the tag for its next save. Of each secret it says how it is, never what it is.

Access\: an API key with scope `settings`

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `settings` or `key` (HTTP bearer) with scope `settings`

Adapter\: `settingsapi`

Answers of settings.display.get

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`View_Display`](#shape-view_display) |

Errors of settings.display.get

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`account_mismatch`](#errors) |
| 412 Precondition Failed | [`stale_version`](#errors) |
| 422 Unprocessable Entity | [`settings_file_foreign`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`secret_without_key`](#errors), [`store_damaged`](#errors), [`store_unavailable`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

### `PUT /api/settings/display` settings.display.save

Save the settings Display

Saves the section whole and answers it as it is then. A secret that is left out or empty stays, and clear removes one.

Access\: an API key with scope `settings`

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `settings` or `key` (HTTP bearer) with scope `settings`

Adapter\: `settingsapi`

After a lost answer\: [`x-resend`](#sending-a-write-again) a client sends it again by itself, with the same tag

Check\: [`settings.display.save.check`](#post-apisettingsdisplaycheck-settingsdisplaysavecheck) takes the same request, changes nothing and says what this call would refuse

Request body\: JSON [`Save_Display_NoSecrets`](#shape-save_display_nosecrets)

Parameters of settings.display.save

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `If-Match` | header | yes | string | | |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. Required on a write by a signed-in session; a write with no principal may omit it. A request authenticated by anything but a session must omit it. A malformed value, or one naming another account, is refused account\_mismatch. |

Answers of settings.display.save

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`View_Display`](#shape-view_display) |

Errors of settings.display.save

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`invalid_body`](#errors), [`bad_body`](#errors), [`if_match_invalid`](#errors), [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`wire_mismatch`](#errors), [`account_mismatch`](#errors) |
| 412 Precondition Failed | [`stale_version`](#errors) |
| 413 Request Entity Too Large | [`body_too_large`](#errors) |
| 415 Unsupported Media Type | [`unsupported_media_type`](#errors) |
| 422 Unprocessable Entity | [`secret_in_the_open`](#errors), [`settings_file_foreign`](#errors) |
| 428 Precondition Required | [`if_match_required`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`secret_without_key`](#errors), [`store_damaged`](#errors), [`store_unavailable`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

### `POST /api/settings/display/check` settings.display.save.check

Check settings.display.save

Takes what settings.display.save takes and saves nothing. It answers which fields that call would refuse, which values cannot be chosen now, and what it warns of.

Access\: an API key with scope `settings`

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `settings` or `key` (HTTP bearer) with scope `settings`

Adapter\: `settingsapi`

After a lost answer\: [`x-resend`](#sending-a-write-again) no client sends it again by itself

Request body\: JSON [`Save_Display_NoSecrets`](#shape-save_display_nosecrets)

Parameters of settings.display.save.check

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. Required on a write by a signed-in session; a write with no principal may omit it. A request authenticated by anything but a session must omit it. A malformed value, or one naming another account, is refused account\_mismatch. |

Answers of settings.display.save.check

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`Checked`](#shape-checked) |

Errors of settings.display.save.check

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`invalid_body`](#errors), [`bad_body`](#errors), [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`wire_mismatch`](#errors), [`account_mismatch`](#errors) |
| 412 Precondition Failed | [`stale_version`](#errors) |
| 413 Request Entity Too Large | [`body_too_large`](#errors) |
| 415 Unsupported Media Type | [`unsupported_media_type`](#errors) |
| 422 Unprocessable Entity | [`secret_in_the_open`](#errors), [`settings_file_foreign`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`secret_without_key`](#errors), [`store_damaged`](#errors), [`store_unavailable`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

### `GET /api/settings/export` settings.export

Take the settings away as a file

Answers one JSON file with every section, and the tables of the app that belong to its settings. No secret is in it, only which ones there were. It asks for the right of each section, and leaves out one that belongs to this installation when the caller may not read it.

Access\: an API key with scope `settings`

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `settings` or `key` (HTTP bearer) with scope `settings`

Adapter\: `settingsapi`

Answers of settings.export

| Status | Answer |
| --- | --- |
| 200 OK | JSON any JSON value |

Reasons of settings.export

| Code | Reasons |
| --- | --- |
| `right_missing` | , and reasons not listed here |

Errors of settings.export

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`right_missing`](#errors), [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`account_mismatch`](#errors) |
| 412 Precondition Failed | [`stale_version`](#errors) |
| 422 Unprocessable Entity | [`settings_file_foreign`](#errors) |
| 426 Upgrade Required | [`http11_required`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`secret_without_key`](#errors), [`store_damaged`](#errors), [`store_unavailable`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

### `GET /api/settings/filters` settings.filters.get

Read the settings Filters

Answers the section as it is, with the tag for its next save. Of each secret it says how it is, never what it is.

Access\: an API key with scope `settings`

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `settings` or `key` (HTTP bearer) with scope `settings`

Adapter\: `settingsapi`

Answers of settings.filters.get

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`View_Filters`](#shape-view_filters) |

Errors of settings.filters.get

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`account_mismatch`](#errors) |
| 412 Precondition Failed | [`stale_version`](#errors) |
| 422 Unprocessable Entity | [`settings_file_foreign`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`secret_without_key`](#errors), [`store_damaged`](#errors), [`store_unavailable`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

### `PUT /api/settings/filters` settings.filters.save

Save the settings Filters

Saves the section whole and answers it as it is then. A secret that is left out or empty stays, and clear removes one.

Access\: an API key with scope `settings`

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `settings` or `key` (HTTP bearer) with scope `settings`

Adapter\: `settingsapi`

After a lost answer\: [`x-resend`](#sending-a-write-again) a client sends it again by itself, with the same tag

Check\: [`settings.filters.save.check`](#post-apisettingsfilterscheck-settingsfilterssavecheck) takes the same request, changes nothing and says what this call would refuse

Request body\: JSON [`Save_Filters_NoSecrets`](#shape-save_filters_nosecrets)

Parameters of settings.filters.save

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `If-Match` | header | yes | string | | |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. Required on a write by a signed-in session; a write with no principal may omit it. A request authenticated by anything but a session must omit it. A malformed value, or one naming another account, is refused account\_mismatch. |

Answers of settings.filters.save

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`View_Filters`](#shape-view_filters) |

Errors of settings.filters.save

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`invalid_body`](#errors), [`bad_body`](#errors), [`if_match_invalid`](#errors), [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`wire_mismatch`](#errors), [`account_mismatch`](#errors) |
| 412 Precondition Failed | [`stale_version`](#errors) |
| 413 Request Entity Too Large | [`body_too_large`](#errors) |
| 415 Unsupported Media Type | [`unsupported_media_type`](#errors) |
| 422 Unprocessable Entity | [`secret_in_the_open`](#errors), [`settings_file_foreign`](#errors) |
| 428 Precondition Required | [`if_match_required`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`secret_without_key`](#errors), [`store_damaged`](#errors), [`store_unavailable`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

### `POST /api/settings/filters/check` settings.filters.save.check

Check settings.filters.save

Takes what settings.filters.save takes and saves nothing. It answers which fields that call would refuse, which values cannot be chosen now, and what it warns of.

Access\: an API key with scope `settings`

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `settings` or `key` (HTTP bearer) with scope `settings`

Adapter\: `settingsapi`

After a lost answer\: [`x-resend`](#sending-a-write-again) no client sends it again by itself

Request body\: JSON [`Save_Filters_NoSecrets`](#shape-save_filters_nosecrets)

Parameters of settings.filters.save.check

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. Required on a write by a signed-in session; a write with no principal may omit it. A request authenticated by anything but a session must omit it. A malformed value, or one naming another account, is refused account\_mismatch. |

Answers of settings.filters.save.check

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`Checked`](#shape-checked) |

Errors of settings.filters.save.check

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`invalid_body`](#errors), [`bad_body`](#errors), [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`wire_mismatch`](#errors), [`account_mismatch`](#errors) |
| 412 Precondition Failed | [`stale_version`](#errors) |
| 413 Request Entity Too Large | [`body_too_large`](#errors) |
| 415 Unsupported Media Type | [`unsupported_media_type`](#errors) |
| 422 Unprocessable Entity | [`secret_in_the_open`](#errors), [`settings_file_foreign`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`secret_without_key`](#errors), [`store_damaged`](#errors), [`store_unavailable`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

### `GET /api/settings/general` settings.general.get

Read the settings General

Answers the section as it is, with the tag for its next save. Of each secret it says how it is, never what it is.

Access\: an API key with scope `settings`

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `settings` or `key` (HTTP bearer) with scope `settings`

Adapter\: `settingsapi`

Answers of settings.general.get

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`View_GeneralSettings`](#shape-view_generalsettings) |

Errors of settings.general.get

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`account_mismatch`](#errors) |
| 412 Precondition Failed | [`stale_version`](#errors) |
| 422 Unprocessable Entity | [`settings_file_foreign`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`secret_without_key`](#errors), [`store_damaged`](#errors), [`store_unavailable`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

### `PUT /api/settings/general` settings.general.save

Save the settings General

Saves the section whole and answers it as it is then. A secret that is left out or empty stays, and clear removes one.

Access\: an API key with scope `settings`

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `settings` or `key` (HTTP bearer) with scope `settings`

Adapter\: `settingsapi`

After a lost answer\: [`x-resend`](#sending-a-write-again) a client sends it again by itself, with the same tag

Check\: [`settings.general.save.check`](#post-apisettingsgeneralcheck-settingsgeneralsavecheck) takes the same request, changes nothing and says what this call would refuse

Request body\: JSON [`Save_GeneralSettings_NoSecrets`](#shape-save_generalsettings_nosecrets)

Parameters of settings.general.save

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `If-Match` | header | yes | string | | |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. Required on a write by a signed-in session; a write with no principal may omit it. A request authenticated by anything but a session must omit it. A malformed value, or one naming another account, is refused account\_mismatch. |

Answers of settings.general.save

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`View_GeneralSettings`](#shape-view_generalsettings) |

Errors of settings.general.save

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`invalid_body`](#errors), [`bad_body`](#errors), [`if_match_invalid`](#errors), [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`wire_mismatch`](#errors), [`account_mismatch`](#errors) |
| 412 Precondition Failed | [`stale_version`](#errors) |
| 413 Request Entity Too Large | [`body_too_large`](#errors) |
| 415 Unsupported Media Type | [`unsupported_media_type`](#errors) |
| 422 Unprocessable Entity | [`secret_in_the_open`](#errors), [`settings_file_foreign`](#errors) |
| 428 Precondition Required | [`if_match_required`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`secret_without_key`](#errors), [`store_damaged`](#errors), [`store_unavailable`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

### `POST /api/settings/general/check` settings.general.save.check

Check settings.general.save

Takes what settings.general.save takes and saves nothing. It answers which fields that call would refuse, which values cannot be chosen now, and what it warns of.

Access\: an API key with scope `settings`

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `settings` or `key` (HTTP bearer) with scope `settings`

Adapter\: `settingsapi`

After a lost answer\: [`x-resend`](#sending-a-write-again) no client sends it again by itself

Request body\: JSON [`Save_GeneralSettings_NoSecrets`](#shape-save_generalsettings_nosecrets)

Parameters of settings.general.save.check

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. Required on a write by a signed-in session; a write with no principal may omit it. A request authenticated by anything but a session must omit it. A malformed value, or one naming another account, is refused account\_mismatch. |

Answers of settings.general.save.check

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`Checked`](#shape-checked) |

Errors of settings.general.save.check

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`invalid_body`](#errors), [`bad_body`](#errors), [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`wire_mismatch`](#errors), [`account_mismatch`](#errors) |
| 412 Precondition Failed | [`stale_version`](#errors) |
| 413 Request Entity Too Large | [`body_too_large`](#errors) |
| 415 Unsupported Media Type | [`unsupported_media_type`](#errors) |
| 422 Unprocessable Entity | [`secret_in_the_open`](#errors), [`settings_file_foreign`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`secret_without_key`](#errors), [`store_damaged`](#errors), [`store_unavailable`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

### `POST /api/settings/import` settings.import

Bring a file of settings in

Takes a file that this app has written, all of it or nothing, in place of what is there. What belongs to this installation, such as its address, stays, and the values of the file are offered where the caller may save all of them. A field that is refused is named by its section, such as mail.port. It asks for the right of every other section, and for what a deletion asks for when a value of it deletes something. What the app deletes, trusts, shares or starts by a value that the file has changed waits until somebody confirms the settings. With the tag of settings.import.check it is refused for another file, and when anything has been saved since that check.

Access\: an API key with scope `settings`

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `settings` or `key` (HTTP bearer) with scope `settings`

Person only\: Reachable only by a person's own session, stepped up where the row requires recent authentication, or by the owner's admin principal; by an API key only where the row takes keys and the app lets this one do it. Actions\: `keep_checks_shorter`.

Adapter\: `settingsapi`

After a lost answer\: [`x-resend`](#sending-a-write-again) no client sends it again by itself

Request body\: JSON any JSON value

Parameters of settings.import

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `tag` | query | no | string | `1` to `64` bytes | |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. Required on a write by a signed-in session; a write with no principal may omit it. A request authenticated by anything but a session must omit it. A malformed value, or one naming another account, is refused account\_mismatch. |

Answers of settings.import

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`Imported`](#shape-imported) |

Reasons of settings.import

| Code | Reasons |
| --- | --- |
| `right_missing` | , and reasons not listed here |

Errors of settings.import

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`invalid_body`](#errors), [`address_host`](#errors), [`address_malformed`](#errors), [`address_path`](#errors), [`address_port`](#errors), [`address_query`](#errors), [`address_scheme`](#errors), [`address_torznab_query`](#errors), [`address_user_info`](#errors), [`bad_body`](#errors), [`bad_query`](#errors), [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`right_missing`](#errors), [`person_required`](#errors), [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`auth_recent_auth_required`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`wire_mismatch`](#errors), [`account_mismatch`](#errors) |
| 412 Precondition Failed | [`stale_version`](#errors) |
| 413 Request Entity Too Large | [`body_too_large`](#errors), [`upload_over_cap`](#errors) |
| 415 Unsupported Media Type | [`unsupported_media_type`](#errors) |
| 422 Unprocessable Entity | [`settings_file_newer`](#errors), [`settings_file_too_old`](#errors), [`settings_file_breaks_rule`](#errors), [`secret_in_the_open`](#errors), [`settings_file_foreign`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`secret_without_key`](#errors), [`store_damaged`](#errors), [`store_unavailable`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

### `POST /api/settings/import/check` settings.import.check

Say what a file of settings would change

Takes the file that settings.import takes, and saves nothing. It answers what would change, with the values that each section would have, what would be refused, what the new values delete, and which secrets somebody has to type. Where a value deletes something, the import asks for the right, the person or the recent sign-in that the deletion takes, and this call does not say whether the caller has them. It asks for the right to read each section beside the right to save it.

Access\: an API key with scope `settings`

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `settings` or `key` (HTTP bearer) with scope `settings`

Adapter\: `settingsapi`

After a lost answer\: [`x-resend`](#sending-a-write-again) no client sends it again by itself

Request body\: JSON any JSON value

Parameters of settings.import.check

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. Required on a write by a signed-in session; a write with no principal may omit it. A request authenticated by anything but a session must omit it. A malformed value, or one naming another account, is refused account\_mismatch. |

Answers of settings.import.check

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`CheckedFile`](#shape-checkedfile) |

Reasons of settings.import.check

| Code | Reasons |
| --- | --- |
| `right_missing` | , and reasons not listed here |

Errors of settings.import.check

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`invalid_body`](#errors), [`address_host`](#errors), [`address_malformed`](#errors), [`address_path`](#errors), [`address_port`](#errors), [`address_query`](#errors), [`address_scheme`](#errors), [`address_torznab_query`](#errors), [`address_user_info`](#errors), [`bad_body`](#errors), [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`right_missing`](#errors), [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`wire_mismatch`](#errors), [`account_mismatch`](#errors) |
| 412 Precondition Failed | [`stale_version`](#errors) |
| 413 Request Entity Too Large | [`body_too_large`](#errors), [`upload_over_cap`](#errors) |
| 415 Unsupported Media Type | [`unsupported_media_type`](#errors) |
| 422 Unprocessable Entity | [`settings_file_newer`](#errors), [`settings_file_too_old`](#errors), [`settings_file_breaks_rule`](#errors), [`secret_in_the_open`](#errors), [`settings_file_foreign`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`secret_without_key`](#errors), [`store_damaged`](#errors), [`store_unavailable`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

### `GET /api/settings/indexer` settings.indexer.get

Read the settings Indexer

Answers the section as it is, with the tag for its next save. Of each secret it says how it is, never what it is.

Access\: an API key with scope `connections`

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `connections` or `key` (HTTP bearer) with scope `connections`

Adapter\: `settingsapi`

Answers of settings.indexer.get

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`View_Indexer`](#shape-view_indexer) |

Errors of settings.indexer.get

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`account_mismatch`](#errors) |
| 412 Precondition Failed | [`stale_version`](#errors) |
| 422 Unprocessable Entity | [`settings_file_foreign`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`secret_without_key`](#errors), [`store_damaged`](#errors), [`store_unavailable`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

### `PUT /api/settings/indexer` settings.indexer.save

Save the settings Indexer

Saves the section whole and answers it as it is then. A secret that is left out or empty stays, and clear removes one.

Access\: an API key with scope `connections`

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `connections` or `key` (HTTP bearer) with scope `connections`

Adapter\: `settingsapi`

After a lost answer\: [`x-resend`](#sending-a-write-again) a client sends it again by itself, with the same tag

Check\: [`settings.indexer.save.check`](#post-apisettingsindexercheck-settingsindexersavecheck) takes the same request, changes nothing and says what this call would refuse

Request body\: JSON [`Save_Indexer_IndexerSecrets`](#shape-save_indexer_indexersecrets)

Parameters of settings.indexer.save

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `If-Match` | header | yes | string | | |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. Required on a write by a signed-in session; a write with no principal may omit it. A request authenticated by anything but a session must omit it. A malformed value, or one naming another account, is refused account\_mismatch. |

Answers of settings.indexer.save

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`View_Indexer`](#shape-view_indexer) |

Errors of settings.indexer.save

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`invalid_body`](#errors), [`address_host`](#errors), [`address_malformed`](#errors), [`address_path`](#errors), [`address_port`](#errors), [`address_query`](#errors), [`address_scheme`](#errors), [`address_torznab_query`](#errors), [`address_user_info`](#errors), [`bad_body`](#errors), [`if_match_invalid`](#errors), [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`wire_mismatch`](#errors), [`account_mismatch`](#errors) |
| 412 Precondition Failed | [`stale_version`](#errors) |
| 413 Request Entity Too Large | [`body_too_large`](#errors) |
| 415 Unsupported Media Type | [`unsupported_media_type`](#errors) |
| 422 Unprocessable Entity | [`secret_in_the_open`](#errors), [`settings_file_foreign`](#errors) |
| 428 Precondition Required | [`if_match_required`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`secret_without_key`](#errors), [`store_damaged`](#errors), [`store_unavailable`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

### `POST /api/settings/indexer/check` settings.indexer.save.check

Check settings.indexer.save

Takes what settings.indexer.save takes and saves nothing. It answers which fields that call would refuse, which values cannot be chosen now, and what it warns of.

Access\: an API key with scope `connections`

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `connections` or `key` (HTTP bearer) with scope `connections`

Adapter\: `settingsapi`

After a lost answer\: [`x-resend`](#sending-a-write-again) no client sends it again by itself

Request body\: JSON [`Save_Indexer_IndexerSecrets`](#shape-save_indexer_indexersecrets)

Parameters of settings.indexer.save.check

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. Required on a write by a signed-in session; a write with no principal may omit it. A request authenticated by anything but a session must omit it. A malformed value, or one naming another account, is refused account\_mismatch. |

Answers of settings.indexer.save.check

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`Checked`](#shape-checked) |

Errors of settings.indexer.save.check

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`invalid_body`](#errors), [`address_host`](#errors), [`address_malformed`](#errors), [`address_path`](#errors), [`address_port`](#errors), [`address_query`](#errors), [`address_scheme`](#errors), [`address_torznab_query`](#errors), [`address_user_info`](#errors), [`bad_body`](#errors), [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`wire_mismatch`](#errors), [`account_mismatch`](#errors) |
| 412 Precondition Failed | [`stale_version`](#errors) |
| 413 Request Entity Too Large | [`body_too_large`](#errors) |
| 415 Unsupported Media Type | [`unsupported_media_type`](#errors) |
| 422 Unprocessable Entity | [`secret_in_the_open`](#errors), [`settings_file_foreign`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`secret_without_key`](#errors), [`store_damaged`](#errors), [`store_unavailable`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

### `POST /api/settings/indexer/test` settings.indexer.test

Test the connection to Prowlarr

Takes the section as a save would send it, and saves nothing\: a key that is left out is the stored one, also for another address. It asks Prowlarr at each address what the indexer behind it can do, which asks no tracker, and answers for each one whether that worked, else the class of the failure and the HTTP status. The AnimeBytes passkey is not tested. One line in the log names the addresses before anything is sent, as scheme, host and port, unless that holds a stored key. A test of exactly what is saved runs through the gate of that address, so a pass turns a refused key back on, and a failure counts nothing against it. 400 invalid\_body names each field a save would refuse, and an address or a key that is missing; 429 cooldown\_active for a second test within 10 seconds.

Access\: an API key with scope `connections`

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `connections` or `key` (HTTP bearer) with scope `connections`

After a lost answer\: [`x-resend`](#sending-a-write-again) no client sends it again by itself

Request body\: JSON [`Save_Indexer_IndexerSecrets`](#shape-save_indexer_indexersecrets)

Parameters of settings.indexer.test

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. Required on a write by a signed-in session; a write with no principal may omit it. A request authenticated by anything but a session must omit it. A malformed value, or one naming another account, is refused account\_mismatch. |

Answers of settings.indexer.test

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`IndexerCheck`](#shape-indexercheck) |

Errors of settings.indexer.test

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`address_host`](#errors), [`address_malformed`](#errors), [`address_path`](#errors), [`address_port`](#errors), [`address_query`](#errors), [`address_scheme`](#errors), [`address_torznab_query`](#errors), [`address_user_info`](#errors), [`invalid_body`](#errors), [`bad_body`](#errors), [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`wire_mismatch`](#errors), [`account_mismatch`](#errors) |
| 413 Request Entity Too Large | [`body_too_large`](#errors) |
| 415 Unsupported Media Type | [`unsupported_media_type`](#errors) |
| 429 Too Many Requests | [`cooldown_active`](#errors), [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`store_unavailable`](#errors), [`store_damaged`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

### `GET /api/settings/log` settings.log.get

Read the settings Log

Answers the section as it is, with the tag for its next save. Of each secret it says how it is, never what it is.

Access\: an API key with scope `settings`

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `settings` or `key` (HTTP bearer) with scope `settings`

Adapter\: `settingsapi`

Answers of settings.log.get

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`View_Log`](#shape-view_log) |

Errors of settings.log.get

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`account_mismatch`](#errors) |
| 412 Precondition Failed | [`stale_version`](#errors) |
| 422 Unprocessable Entity | [`settings_file_foreign`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`secret_without_key`](#errors), [`store_damaged`](#errors), [`store_unavailable`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

### `PUT /api/settings/log` settings.log.save

Save the settings Log

Saves the section whole and answers it as it is then. A secret that is left out or empty stays, and clear removes one.

Access\: an API key with scope `settings`

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `settings` or `key` (HTTP bearer) with scope `settings`

Adapter\: `settingsapi`

After a lost answer\: [`x-resend`](#sending-a-write-again) a client sends it again by itself, with the same tag

Check\: [`settings.log.save.check`](#post-apisettingslogcheck-settingslogsavecheck) takes the same request, changes nothing and says what this call would refuse

Request body\: JSON [`Save_Log_NoSecrets`](#shape-save_log_nosecrets)

Parameters of settings.log.save

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `If-Match` | header | yes | string | | |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. Required on a write by a signed-in session; a write with no principal may omit it. A request authenticated by anything but a session must omit it. A malformed value, or one naming another account, is refused account\_mismatch. |

Answers of settings.log.save

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`View_Log`](#shape-view_log) |

Errors of settings.log.save

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`invalid_body`](#errors), [`bad_body`](#errors), [`if_match_invalid`](#errors), [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`wire_mismatch`](#errors), [`account_mismatch`](#errors) |
| 412 Precondition Failed | [`stale_version`](#errors) |
| 413 Request Entity Too Large | [`body_too_large`](#errors) |
| 415 Unsupported Media Type | [`unsupported_media_type`](#errors) |
| 422 Unprocessable Entity | [`secret_in_the_open`](#errors), [`settings_file_foreign`](#errors) |
| 428 Precondition Required | [`if_match_required`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`secret_without_key`](#errors), [`store_damaged`](#errors), [`store_unavailable`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

### `POST /api/settings/log/check` settings.log.save.check

Check settings.log.save

Takes what settings.log.save takes and saves nothing. It answers which fields that call would refuse, which values cannot be chosen now, and what it warns of.

Access\: an API key with scope `settings`

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `settings` or `key` (HTTP bearer) with scope `settings`

Adapter\: `settingsapi`

After a lost answer\: [`x-resend`](#sending-a-write-again) no client sends it again by itself

Request body\: JSON [`Save_Log_NoSecrets`](#shape-save_log_nosecrets)

Parameters of settings.log.save.check

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. Required on a write by a signed-in session; a write with no principal may omit it. A request authenticated by anything but a session must omit it. A malformed value, or one naming another account, is refused account\_mismatch. |

Answers of settings.log.save.check

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`Checked`](#shape-checked) |

Errors of settings.log.save.check

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`invalid_body`](#errors), [`bad_body`](#errors), [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`wire_mismatch`](#errors), [`account_mismatch`](#errors) |
| 412 Precondition Failed | [`stale_version`](#errors) |
| 413 Request Entity Too Large | [`body_too_large`](#errors) |
| 415 Unsupported Media Type | [`unsupported_media_type`](#errors) |
| 422 Unprocessable Entity | [`secret_in_the_open`](#errors), [`settings_file_foreign`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`secret_without_key`](#errors), [`store_damaged`](#errors), [`store_unavailable`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

### `GET /api/settings/radarr` settings.radarr.get

Read the settings Radarr

Answers the section as it is, with the tag for its next save. Of each secret it says how it is, never what it is.

Access\: an API key with scope `connections`

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `connections` or `key` (HTTP bearer) with scope `connections`

Adapter\: `settingsapi`

Answers of settings.radarr.get

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`View_ArrConnection`](#shape-view_arrconnection) |

Errors of settings.radarr.get

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`account_mismatch`](#errors) |
| 412 Precondition Failed | [`stale_version`](#errors) |
| 422 Unprocessable Entity | [`settings_file_foreign`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`secret_without_key`](#errors), [`store_damaged`](#errors), [`store_unavailable`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

### `PUT /api/settings/radarr` settings.radarr.save

Save the settings Radarr

Saves the section whole and answers it as it is then. A secret that is left out or empty stays, and clear removes one.

Access\: an API key with scope `connections`

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `connections` or `key` (HTTP bearer) with scope `connections`

Adapter\: `settingsapi`

After a lost answer\: [`x-resend`](#sending-a-write-again) a client sends it again by itself, with the same tag

Check\: [`settings.radarr.save.check`](#post-apisettingsradarrcheck-settingsradarrsavecheck) takes the same request, changes nothing and says what this call would refuse

Request body\: JSON [`Save_ArrConnection_ArrSecrets`](#shape-save_arrconnection_arrsecrets)

Parameters of settings.radarr.save

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `If-Match` | header | yes | string | | |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. Required on a write by a signed-in session; a write with no principal may omit it. A request authenticated by anything but a session must omit it. A malformed value, or one naming another account, is refused account\_mismatch. |

Answers of settings.radarr.save

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`View_ArrConnection`](#shape-view_arrconnection) |

Errors of settings.radarr.save

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`invalid_body`](#errors), [`address_host`](#errors), [`address_malformed`](#errors), [`address_path`](#errors), [`address_port`](#errors), [`address_query`](#errors), [`address_scheme`](#errors), [`address_torznab_query`](#errors), [`address_user_info`](#errors), [`bad_body`](#errors), [`if_match_invalid`](#errors), [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`wire_mismatch`](#errors), [`account_mismatch`](#errors) |
| 412 Precondition Failed | [`stale_version`](#errors) |
| 413 Request Entity Too Large | [`body_too_large`](#errors) |
| 415 Unsupported Media Type | [`unsupported_media_type`](#errors) |
| 422 Unprocessable Entity | [`secret_in_the_open`](#errors), [`settings_file_foreign`](#errors) |
| 428 Precondition Required | [`if_match_required`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`secret_without_key`](#errors), [`store_damaged`](#errors), [`store_unavailable`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

### `POST /api/settings/radarr/check` settings.radarr.save.check

Check settings.radarr.save

Takes what settings.radarr.save takes and saves nothing. It answers which fields that call would refuse, which values cannot be chosen now, and what it warns of.

Access\: an API key with scope `connections`

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `connections` or `key` (HTTP bearer) with scope `connections`

Adapter\: `settingsapi`

After a lost answer\: [`x-resend`](#sending-a-write-again) no client sends it again by itself

Request body\: JSON [`Save_ArrConnection_ArrSecrets`](#shape-save_arrconnection_arrsecrets)

Parameters of settings.radarr.save.check

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. Required on a write by a signed-in session; a write with no principal may omit it. A request authenticated by anything but a session must omit it. A malformed value, or one naming another account, is refused account\_mismatch. |

Answers of settings.radarr.save.check

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`Checked`](#shape-checked) |

Errors of settings.radarr.save.check

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`invalid_body`](#errors), [`address_host`](#errors), [`address_malformed`](#errors), [`address_path`](#errors), [`address_port`](#errors), [`address_query`](#errors), [`address_scheme`](#errors), [`address_torznab_query`](#errors), [`address_user_info`](#errors), [`bad_body`](#errors), [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`wire_mismatch`](#errors), [`account_mismatch`](#errors) |
| 412 Precondition Failed | [`stale_version`](#errors) |
| 413 Request Entity Too Large | [`body_too_large`](#errors) |
| 415 Unsupported Media Type | [`unsupported_media_type`](#errors) |
| 422 Unprocessable Entity | [`secret_in_the_open`](#errors), [`settings_file_foreign`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`secret_without_key`](#errors), [`store_damaged`](#errors), [`store_unavailable`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

### `POST /api/settings/radarr/test` settings.radarr.test

Test the connection to Radarr

Takes the section as a save would send it, and saves nothing\: a key that is left out is the stored one, also for another address. It reads Radarr's version and API generation and then its list for the count, all under a deadline 25 seconds after the check starts, the step it cuts failing as arr\_timeout. One line in the log names the address before anything is sent, as scheme, host and port, unless that holds a stored key. A test of exactly what is saved runs through the gate of Radarr, so a pass turns a refused key back on, unless the list still has the key refused, and a failure counts nothing against it. outcome connected carries the version, the API generation and, for Sonarr, anime\_ids, then items or list\_failure; outcome failed carries failure and, when the check named what to fix, reason\: key, base\_path, url, wrong\_app, unsupported, not\_arr\_api or server (none for a gate refusal or a check the budget cut). 400 invalid\_body names each field a save would refuse, and an address or a key that is missing; 429 cooldown\_active for a second test within 10 seconds.

Access\: an API key with scope `connections`

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `connections` or `key` (HTTP bearer) with scope `connections`

After a lost answer\: [`x-resend`](#sending-a-write-again) no client sends it again by itself

Request body\: JSON [`Save_ArrConnection_ArrSecrets`](#shape-save_arrconnection_arrsecrets)

Parameters of settings.radarr.test

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. Required on a write by a signed-in session; a write with no principal may omit it. A request authenticated by anything but a session must omit it. A malformed value, or one naming another account, is refused account\_mismatch. |

Answers of settings.radarr.test

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`ConnectionCheck`](#shape-connectioncheck) |

Errors of settings.radarr.test

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`address_host`](#errors), [`address_malformed`](#errors), [`address_path`](#errors), [`address_port`](#errors), [`address_query`](#errors), [`address_scheme`](#errors), [`address_torznab_query`](#errors), [`address_user_info`](#errors), [`invalid_body`](#errors), [`bad_body`](#errors), [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`wire_mismatch`](#errors), [`account_mismatch`](#errors) |
| 413 Request Entity Too Large | [`body_too_large`](#errors) |
| 415 Unsupported Media Type | [`unsupported_media_type`](#errors) |
| 429 Too Many Requests | [`cooldown_active`](#errors), [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`store_unavailable`](#errors), [`store_damaged`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

### `GET /api/settings/sections` settings.sections

List the sections of the settings

Answers each section that the caller may read, without its values\: whether anybody has saved it, whether something of it is no longer valid, and whether a secret has to be typed again. It says as well what the app cannot work without and is not set now, and whether somebody has confirmed the settings\: until then the app deletes, trusts and shares nothing by them.

Access\: an API key with scope `settings`

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `settings` or `key` (HTTP bearer) with scope `settings`

Adapter\: `settingsapi`

Answers of settings.sections

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`Sections`](#shape-sections) |

Errors of settings.sections

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`account_mismatch`](#errors) |
| 412 Precondition Failed | [`stale_version`](#errors) |
| 422 Unprocessable Entity | [`settings_file_foreign`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`secret_without_key`](#errors), [`store_damaged`](#errors), [`store_unavailable`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

### `GET /api/settings/sonarr` settings.sonarr.get

Read the settings Sonarr

Answers the section as it is, with the tag for its next save. Of each secret it says how it is, never what it is.

Access\: an API key with scope `connections`

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `connections` or `key` (HTTP bearer) with scope `connections`

Adapter\: `settingsapi`

Answers of settings.sonarr.get

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`View_ArrConnection`](#shape-view_arrconnection) |

Errors of settings.sonarr.get

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`account_mismatch`](#errors) |
| 412 Precondition Failed | [`stale_version`](#errors) |
| 422 Unprocessable Entity | [`settings_file_foreign`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`secret_without_key`](#errors), [`store_damaged`](#errors), [`store_unavailable`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

### `PUT /api/settings/sonarr` settings.sonarr.save

Save the settings Sonarr

Saves the section whole and answers it as it is then. A secret that is left out or empty stays, and clear removes one.

Access\: an API key with scope `connections`

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `connections` or `key` (HTTP bearer) with scope `connections`

Adapter\: `settingsapi`

After a lost answer\: [`x-resend`](#sending-a-write-again) a client sends it again by itself, with the same tag

Check\: [`settings.sonarr.save.check`](#post-apisettingssonarrcheck-settingssonarrsavecheck) takes the same request, changes nothing and says what this call would refuse

Request body\: JSON [`Save_ArrConnection_ArrSecrets`](#shape-save_arrconnection_arrsecrets)

Parameters of settings.sonarr.save

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `If-Match` | header | yes | string | | |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. Required on a write by a signed-in session; a write with no principal may omit it. A request authenticated by anything but a session must omit it. A malformed value, or one naming another account, is refused account\_mismatch. |

Answers of settings.sonarr.save

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`View_ArrConnection`](#shape-view_arrconnection) |

Errors of settings.sonarr.save

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`invalid_body`](#errors), [`address_host`](#errors), [`address_malformed`](#errors), [`address_path`](#errors), [`address_port`](#errors), [`address_query`](#errors), [`address_scheme`](#errors), [`address_torznab_query`](#errors), [`address_user_info`](#errors), [`bad_body`](#errors), [`if_match_invalid`](#errors), [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`wire_mismatch`](#errors), [`account_mismatch`](#errors) |
| 412 Precondition Failed | [`stale_version`](#errors) |
| 413 Request Entity Too Large | [`body_too_large`](#errors) |
| 415 Unsupported Media Type | [`unsupported_media_type`](#errors) |
| 422 Unprocessable Entity | [`secret_in_the_open`](#errors), [`settings_file_foreign`](#errors) |
| 428 Precondition Required | [`if_match_required`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`secret_without_key`](#errors), [`store_damaged`](#errors), [`store_unavailable`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

### `POST /api/settings/sonarr/check` settings.sonarr.save.check

Check settings.sonarr.save

Takes what settings.sonarr.save takes and saves nothing. It answers which fields that call would refuse, which values cannot be chosen now, and what it warns of.

Access\: an API key with scope `connections`

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `connections` or `key` (HTTP bearer) with scope `connections`

Adapter\: `settingsapi`

After a lost answer\: [`x-resend`](#sending-a-write-again) no client sends it again by itself

Request body\: JSON [`Save_ArrConnection_ArrSecrets`](#shape-save_arrconnection_arrsecrets)

Parameters of settings.sonarr.save.check

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. Required on a write by a signed-in session; a write with no principal may omit it. A request authenticated by anything but a session must omit it. A malformed value, or one naming another account, is refused account\_mismatch. |

Answers of settings.sonarr.save.check

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`Checked`](#shape-checked) |

Errors of settings.sonarr.save.check

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`invalid_body`](#errors), [`address_host`](#errors), [`address_malformed`](#errors), [`address_path`](#errors), [`address_port`](#errors), [`address_query`](#errors), [`address_scheme`](#errors), [`address_torznab_query`](#errors), [`address_user_info`](#errors), [`bad_body`](#errors), [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`wire_mismatch`](#errors), [`account_mismatch`](#errors) |
| 412 Precondition Failed | [`stale_version`](#errors) |
| 413 Request Entity Too Large | [`body_too_large`](#errors) |
| 415 Unsupported Media Type | [`unsupported_media_type`](#errors) |
| 422 Unprocessable Entity | [`secret_in_the_open`](#errors), [`settings_file_foreign`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`secret_without_key`](#errors), [`store_damaged`](#errors), [`store_unavailable`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

### `POST /api/settings/sonarr/test` settings.sonarr.test

Test the connection to Sonarr

Takes the section as a save would send it, and saves nothing\: a key that is left out is the stored one, also for another address. It reads Sonarr's version and API generation and then its list for the count, all under a deadline 25 seconds after the check starts, the step it cuts failing as arr\_timeout. One line in the log names the address before anything is sent, as scheme, host and port, unless that holds a stored key. A test of exactly what is saved runs through the gate of Sonarr, so a pass turns a refused key back on, unless the list still has the key refused, and a failure counts nothing against it. outcome connected carries the version, the API generation and, for Sonarr, anime\_ids, then items or list\_failure; outcome failed carries failure and, when the check named what to fix, reason\: key, base\_path, url, wrong\_app, unsupported, not\_arr\_api or server (none for a gate refusal or a check the budget cut). 400 invalid\_body names each field a save would refuse, and an address or a key that is missing; 429 cooldown\_active for a second test within 10 seconds.

Access\: an API key with scope `connections`

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `connections` or `key` (HTTP bearer) with scope `connections`

After a lost answer\: [`x-resend`](#sending-a-write-again) no client sends it again by itself

Request body\: JSON [`Save_ArrConnection_ArrSecrets`](#shape-save_arrconnection_arrsecrets)

Parameters of settings.sonarr.test

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. Required on a write by a signed-in session; a write with no principal may omit it. A request authenticated by anything but a session must omit it. A malformed value, or one naming another account, is refused account\_mismatch. |

Answers of settings.sonarr.test

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`ConnectionCheck`](#shape-connectioncheck) |

Errors of settings.sonarr.test

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`address_host`](#errors), [`address_malformed`](#errors), [`address_path`](#errors), [`address_port`](#errors), [`address_query`](#errors), [`address_scheme`](#errors), [`address_torznab_query`](#errors), [`address_user_info`](#errors), [`invalid_body`](#errors), [`bad_body`](#errors), [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`wire_mismatch`](#errors), [`account_mismatch`](#errors) |
| 413 Request Entity Too Large | [`body_too_large`](#errors) |
| 415 Unsupported Media Type | [`unsupported_media_type`](#errors) |
| 429 Too Many Requests | [`cooldown_active`](#errors), [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`store_unavailable`](#errors), [`store_damaged`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

## Area `signin`

The settings of the app\: each section by itself, their history, and all of them as one file.

### `GET /api/signin/address` signin.address.get

Read the settings Address

Answers the section as it is, with the tag for its next save. Of each secret it says how it is, never what it is.

Access\: an API key with scope `settings`

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `settings` or `key` (HTTP bearer) with scope `settings`

Adapter\: `settingsapi`

Answers of signin.address.get

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`View_Address`](#shape-view_address) |

Errors of signin.address.get

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`account_mismatch`](#errors) |
| 412 Precondition Failed | [`stale_version`](#errors) |
| 422 Unprocessable Entity | [`settings_file_foreign`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`secret_without_key`](#errors), [`store_damaged`](#errors), [`store_unavailable`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

### `PUT /api/signin/address` signin.address.save

Save the settings Address

Saves the section whole and answers it as it is then. A secret that is left out or empty stays, and clear removes one.

Access\: a signed-in session with scope `owner`, after a recent full sign-in, a person's own session and never an API key

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `owner`

Person only\: Reachable only by a person's own session, stepped up where the row requires recent authentication, or by the owner's admin principal; by an API key only where the row takes keys and the app lets this one do it.

Adapter\: `settingsapi`

After a lost answer\: [`x-resend`](#sending-a-write-again) a client sends it again by itself, with the same tag

Check\: [`signin.address.save.check`](#post-apisigninaddresscheck-signinaddresssavecheck) takes the same request, changes nothing and says what this call would refuse; it warns with `address_passkeys_stop`, `address_people_locked_out`

Request body\: JSON [`Save_Address_NoSecrets`](#shape-save_address_nosecrets)

Parameters of signin.address.save

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `If-Match` | header | yes | string | | |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. Required on a write by a signed-in session; a write with no principal may omit it. A request authenticated by anything but a session must omit it. A malformed value, or one naming another account, is refused account\_mismatch. |

Answers of signin.address.save

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`View_Address`](#shape-view_address) |

Errors of signin.address.save

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`invalid_body`](#errors), [`bad_body`](#errors), [`if_match_invalid`](#errors), [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_recent_auth_required`](#errors), [`auth_right_required`](#errors), [`person_required`](#errors), [`auth_https_required`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`wire_mismatch`](#errors), [`account_mismatch`](#errors) |
| 412 Precondition Failed | [`stale_version`](#errors) |
| 413 Request Entity Too Large | [`body_too_large`](#errors) |
| 415 Unsupported Media Type | [`unsupported_media_type`](#errors) |
| 422 Unprocessable Entity | [`secret_in_the_open`](#errors), [`address_opened_elsewhere`](#errors), [`address_hidden_by_proxy`](#errors), [`address_needs_number`](#errors), [`address_old_name_missing`](#errors), [`address_shuts_this_page`](#errors), [`settings_file_foreign`](#errors) |
| 428 Precondition Required | [`if_match_required`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`secret_without_key`](#errors), [`store_damaged`](#errors), [`store_unavailable`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

### `POST /api/signin/address/check` signin.address.save.check

Check signin.address.save

Takes what signin.address.save takes and saves nothing. It answers which fields that call would refuse, which values cannot be chosen now, and what it warns of.

Access\: a signed-in session with scope `owner`, a person's own session and never an API key

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `owner`

Person only\: Reachable only by a person's own session, stepped up where the row requires recent authentication, or by the owner's admin principal; by an API key only where the row takes keys and the app lets this one do it.

Adapter\: `settingsapi`

After a lost answer\: [`x-resend`](#sending-a-write-again) no client sends it again by itself

Request body\: JSON [`Save_Address_NoSecrets`](#shape-save_address_nosecrets)

Parameters of signin.address.save.check

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. Required on a write by a signed-in session; a write with no principal may omit it. A request authenticated by anything but a session must omit it. A malformed value, or one naming another account, is refused account\_mismatch. |

Answers of signin.address.save.check

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`Checked`](#shape-checked) |

Errors of signin.address.save.check

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`invalid_body`](#errors), [`bad_body`](#errors), [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_recent_auth_required`](#errors), [`auth_right_required`](#errors), [`person_required`](#errors), [`auth_https_required`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`wire_mismatch`](#errors), [`account_mismatch`](#errors) |
| 412 Precondition Failed | [`stale_version`](#errors) |
| 413 Request Entity Too Large | [`body_too_large`](#errors) |
| 415 Unsupported Media Type | [`unsupported_media_type`](#errors) |
| 422 Unprocessable Entity | [`secret_in_the_open`](#errors), [`address_opened_elsewhere`](#errors), [`address_hidden_by_proxy`](#errors), [`address_needs_number`](#errors), [`address_old_name_missing`](#errors), [`address_shuts_this_page`](#errors), [`settings_file_foreign`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`secret_without_key`](#errors), [`store_damaged`](#errors), [`store_unavailable`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

### `GET /api/signin/changes` signin.changes

Page through the history of the settings

Answers who changed which fields and when, newest first. It never has a value. It holds the last 1,000 changes, and only those of sections that the caller may read.

Access\: an API key with scope `settings`

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `settings` or `key` (HTTP bearer) with scope `settings`

Adapter\: `settingsapi`

Parameters of signin.changes

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `cursor` | query | no | string | at most `1416` bytes | |
| `limit` | query | no | integer | `1` to `200` | |

Answers of signin.changes

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`List_Change`](#shape-list_change) |

Errors of signin.changes

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`bad_query`](#errors), [`cursor_invalid`](#errors), [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`account_mismatch`](#errors) |
| 412 Precondition Failed | [`stale_version`](#errors) |
| 422 Unprocessable Entity | [`settings_file_foreign`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`secret_without_key`](#errors), [`store_damaged`](#errors), [`store_unavailable`](#errors), [`sealing_key_unavailable`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

### `GET /api/signin/export` signin.export

Take the settings away as a file

Answers one JSON file with every section, and the tables of the app that belong to its settings. No secret is in it, only which ones there were. It asks for the right of each section, and leaves out one that belongs to this installation when the caller may not read it.

Access\: an API key with scope `settings`

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `settings` or `key` (HTTP bearer) with scope `settings`

Adapter\: `settingsapi`

Answers of signin.export

| Status | Answer |
| --- | --- |
| 200 OK | JSON any JSON value |

Reasons of signin.export

| Code | Reasons |
| --- | --- |
| `right_missing` | , and reasons not listed here |

Errors of signin.export

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`right_missing`](#errors), [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`account_mismatch`](#errors) |
| 412 Precondition Failed | [`stale_version`](#errors) |
| 422 Unprocessable Entity | [`settings_file_foreign`](#errors) |
| 426 Upgrade Required | [`http11_required`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`secret_without_key`](#errors), [`store_damaged`](#errors), [`store_unavailable`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

### `GET /api/signin/factors` signin.factors.get

Read the settings How people sign in

Answers the section as it is, with the tag for its next save. Of each secret it says how it is, never what it is.

Access\: an API key with scope `settings`

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `settings` or `key` (HTTP bearer) with scope `settings`

Adapter\: `settingsapi`

Answers of signin.factors.get

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`View_Factors`](#shape-view_factors) |

Errors of signin.factors.get

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`account_mismatch`](#errors) |
| 412 Precondition Failed | [`stale_version`](#errors) |
| 422 Unprocessable Entity | [`settings_file_foreign`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`secret_without_key`](#errors), [`store_damaged`](#errors), [`store_unavailable`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

### `PUT /api/signin/factors` signin.factors.save

Save the settings How people sign in

Saves the section whole and answers it as it is then. A secret that is left out or empty stays, and clear removes one.

Access\: a signed-in session with scope `owner`, after a recent full sign-in, a person's own session and never an API key

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `owner`

Person only\: Reachable only by a person's own session, stepped up where the row requires recent authentication, or by the owner's admin principal; by an API key only where the row takes keys and the app lets this one do it.

Adapter\: `settingsapi`

After a lost answer\: [`x-resend`](#sending-a-write-again) a client sends it again by itself, with the same tag

Check\: [`signin.factors.save.check`](#post-apisigninfactorscheck-signinfactorssavecheck) takes the same request, changes nothing and says what this call would refuse; it warns with `factors_people_locked_out`, `factors_sign_in_again`

Request body\: JSON [`Save_Factors_NoSecrets`](#shape-save_factors_nosecrets)

Parameters of signin.factors.save

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `If-Match` | header | yes | string | | |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. Required on a write by a signed-in session; a write with no principal may omit it. A request authenticated by anything but a session must omit it. A malformed value, or one naming another account, is refused account\_mismatch. |

Answers of signin.factors.save

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`View_Factors`](#shape-view_factors) |

Errors of signin.factors.save

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`invalid_body`](#errors), [`bad_body`](#errors), [`if_match_invalid`](#errors), [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_recent_auth_required`](#errors), [`auth_right_required`](#errors), [`person_required`](#errors), [`auth_https_required`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`wire_mismatch`](#errors), [`account_mismatch`](#errors) |
| 412 Precondition Failed | [`stale_version`](#errors) |
| 413 Request Entity Too Large | [`body_too_large`](#errors) |
| 415 Unsupported Media Type | [`unsupported_media_type`](#errors) |
| 422 Unprocessable Entity | [`secret_in_the_open`](#errors), [`factors_owner_needs_one`](#errors), [`factors_yours_first`](#errors), [`settings_file_foreign`](#errors) |
| 428 Precondition Required | [`if_match_required`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`secret_without_key`](#errors), [`store_damaged`](#errors), [`store_unavailable`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

### `POST /api/signin/factors/check` signin.factors.save.check

Check signin.factors.save

Takes what signin.factors.save takes and saves nothing. It answers which fields that call would refuse, which values cannot be chosen now, and what it warns of.

Access\: a signed-in session with scope `owner`, a person's own session and never an API key

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `owner`

Person only\: Reachable only by a person's own session, stepped up where the row requires recent authentication, or by the owner's admin principal; by an API key only where the row takes keys and the app lets this one do it.

Adapter\: `settingsapi`

After a lost answer\: [`x-resend`](#sending-a-write-again) no client sends it again by itself

Request body\: JSON [`Save_Factors_NoSecrets`](#shape-save_factors_nosecrets)

Parameters of signin.factors.save.check

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. Required on a write by a signed-in session; a write with no principal may omit it. A request authenticated by anything but a session must omit it. A malformed value, or one naming another account, is refused account\_mismatch. |

Answers of signin.factors.save.check

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`Checked`](#shape-checked) |

Errors of signin.factors.save.check

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`invalid_body`](#errors), [`bad_body`](#errors), [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_recent_auth_required`](#errors), [`auth_right_required`](#errors), [`person_required`](#errors), [`auth_https_required`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`wire_mismatch`](#errors), [`account_mismatch`](#errors) |
| 412 Precondition Failed | [`stale_version`](#errors) |
| 413 Request Entity Too Large | [`body_too_large`](#errors) |
| 415 Unsupported Media Type | [`unsupported_media_type`](#errors) |
| 422 Unprocessable Entity | [`secret_in_the_open`](#errors), [`factors_owner_needs_one`](#errors), [`factors_yours_first`](#errors), [`settings_file_foreign`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`secret_without_key`](#errors), [`store_damaged`](#errors), [`store_unavailable`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

### `POST /api/signin/import` signin.import

Bring a file of settings in

Takes a file that this app has written, all of it or nothing, in place of what is there. What belongs to this installation, such as its address, stays, and the values of the file are offered where the caller may save all of them. A field that is refused is named by its section, such as mail.port. It asks for the right of every other section, and for what a deletion asks for when a value of it deletes something. What the app deletes, trusts, shares or starts by a value that the file has changed waits until somebody confirms the settings. With the tag of signin.import.check it is refused for another file, and when anything has been saved since that check.

Access\: a signed-in session with scope `owner`, after a recent full sign-in, a person's own session and never an API key

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `owner`

Person only\: Reachable only by a person's own session, stepped up where the row requires recent authentication, or by the owner's admin principal; by an API key only where the row takes keys and the app lets this one do it.

Adapter\: `settingsapi`

After a lost answer\: [`x-resend`](#sending-a-write-again) no client sends it again by itself

Request body\: JSON any JSON value

Parameters of signin.import

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `tag` | query | no | string | `1` to `64` bytes | |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. Required on a write by a signed-in session; a write with no principal may omit it. A request authenticated by anything but a session must omit it. A malformed value, or one naming another account, is refused account\_mismatch. |

Answers of signin.import

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`Imported`](#shape-imported) |

Reasons of signin.import

| Code | Reasons |
| --- | --- |
| `right_missing` | , and reasons not listed here |

Errors of signin.import

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`invalid_body`](#errors), [`bad_body`](#errors), [`bad_query`](#errors), [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`right_missing`](#errors), [`auth_recent_auth_required`](#errors), [`auth_right_required`](#errors), [`person_required`](#errors), [`auth_https_required`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`wire_mismatch`](#errors), [`account_mismatch`](#errors) |
| 412 Precondition Failed | [`stale_version`](#errors) |
| 413 Request Entity Too Large | [`body_too_large`](#errors), [`upload_over_cap`](#errors) |
| 415 Unsupported Media Type | [`unsupported_media_type`](#errors) |
| 422 Unprocessable Entity | [`settings_file_newer`](#errors), [`settings_file_too_old`](#errors), [`settings_file_breaks_rule`](#errors), [`secret_in_the_open`](#errors), [`address_opened_elsewhere`](#errors), [`address_hidden_by_proxy`](#errors), [`address_needs_number`](#errors), [`address_old_name_missing`](#errors), [`address_shuts_this_page`](#errors), [`factors_owner_needs_one`](#errors), [`factors_yours_first`](#errors), [`settings_file_foreign`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`secret_without_key`](#errors), [`store_damaged`](#errors), [`store_unavailable`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

### `GET /api/signin/sections` signin.sections

List the sections of the settings

Answers each section that the caller may read, without its values\: whether anybody has saved it, whether something of it is no longer valid, and whether a secret has to be typed again. It says as well what the app cannot work without and is not set now, and whether somebody has confirmed the settings\: until then the app deletes, trusts and shares nothing by them.

Access\: an API key with scope `settings`

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `settings` or `key` (HTTP bearer) with scope `settings`

Adapter\: `settingsapi`

Answers of signin.sections

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`Sections`](#shape-sections) |

Errors of signin.sections

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`account_mismatch`](#errors) |
| 412 Precondition Failed | [`stale_version`](#errors) |
| 422 Unprocessable Entity | [`settings_file_foreign`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`secret_without_key`](#errors), [`store_damaged`](#errors), [`store_unavailable`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

### `GET /api/signin/stay` signin.stay.get

Read the settings How long somebody stays signed in

Answers the section as it is, with the tag for its next save. Of each secret it says how it is, never what it is.

Access\: an API key with scope `settings`

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `settings` or `key` (HTTP bearer) with scope `settings`

Adapter\: `settingsapi`

Answers of signin.stay.get

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`View_Stay`](#shape-view_stay) |

Errors of signin.stay.get

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`account_mismatch`](#errors) |
| 412 Precondition Failed | [`stale_version`](#errors) |
| 422 Unprocessable Entity | [`settings_file_foreign`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`secret_without_key`](#errors), [`store_damaged`](#errors), [`store_unavailable`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

### `PUT /api/signin/stay` signin.stay.save

Save the settings How long somebody stays signed in

Saves the section whole and answers it as it is then. A secret that is left out or empty stays, and clear removes one.

Access\: a signed-in session with scope `owner`, after a recent full sign-in, a person's own session and never an API key

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `owner`

Person only\: Reachable only by a person's own session, stepped up where the row requires recent authentication, or by the owner's admin principal; by an API key only where the row takes keys and the app lets this one do it.

Adapter\: `settingsapi`

After a lost answer\: [`x-resend`](#sending-a-write-again) a client sends it again by itself, with the same tag

Check\: [`signin.stay.save.check`](#post-apisigninstaycheck-signinstaysavecheck) takes the same request, changes nothing and says what this call would refuse

Request body\: JSON [`Save_Stay_NoSecrets`](#shape-save_stay_nosecrets)

Parameters of signin.stay.save

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `If-Match` | header | yes | string | | |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. Required on a write by a signed-in session; a write with no principal may omit it. A request authenticated by anything but a session must omit it. A malformed value, or one naming another account, is refused account\_mismatch. |

Answers of signin.stay.save

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`View_Stay`](#shape-view_stay) |

Errors of signin.stay.save

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`invalid_body`](#errors), [`bad_body`](#errors), [`if_match_invalid`](#errors), [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_recent_auth_required`](#errors), [`auth_right_required`](#errors), [`person_required`](#errors), [`auth_https_required`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`wire_mismatch`](#errors), [`account_mismatch`](#errors) |
| 412 Precondition Failed | [`stale_version`](#errors) |
| 413 Request Entity Too Large | [`body_too_large`](#errors) |
| 415 Unsupported Media Type | [`unsupported_media_type`](#errors) |
| 422 Unprocessable Entity | [`secret_in_the_open`](#errors), [`settings_file_foreign`](#errors) |
| 428 Precondition Required | [`if_match_required`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`secret_without_key`](#errors), [`store_damaged`](#errors), [`store_unavailable`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

### `POST /api/signin/stay/check` signin.stay.save.check

Check signin.stay.save

Takes what signin.stay.save takes and saves nothing. It answers which fields that call would refuse, which values cannot be chosen now, and what it warns of.

Access\: a signed-in session with scope `owner`, a person's own session and never an API key

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `owner`

Person only\: Reachable only by a person's own session, stepped up where the row requires recent authentication, or by the owner's admin principal; by an API key only where the row takes keys and the app lets this one do it.

Adapter\: `settingsapi`

After a lost answer\: [`x-resend`](#sending-a-write-again) no client sends it again by itself

Request body\: JSON [`Save_Stay_NoSecrets`](#shape-save_stay_nosecrets)

Parameters of signin.stay.save.check

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. Required on a write by a signed-in session; a write with no principal may omit it. A request authenticated by anything but a session must omit it. A malformed value, or one naming another account, is refused account\_mismatch. |

Answers of signin.stay.save.check

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`Checked`](#shape-checked) |

Errors of signin.stay.save.check

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`invalid_body`](#errors), [`bad_body`](#errors), [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_recent_auth_required`](#errors), [`auth_right_required`](#errors), [`person_required`](#errors), [`auth_https_required`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`wire_mismatch`](#errors), [`account_mismatch`](#errors) |
| 412 Precondition Failed | [`stale_version`](#errors) |
| 413 Request Entity Too Large | [`body_too_large`](#errors) |
| 415 Unsupported Media Type | [`unsupported_media_type`](#errors) |
| 422 Unprocessable Entity | [`secret_in_the_open`](#errors), [`settings_file_foreign`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`secret_without_key`](#errors), [`store_damaged`](#errors), [`store_unavailable`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

## Area `status`

What is wrong, the state of each component, the notices that stand, and the pass queue.

### `GET /api/status/codes/all` status.codes.all

What can be wrong

Every code that a condition can have\: what it means, whether it is a problem or a warning, what its id names, and its facts.

Access\: an API key with scope `view`

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `view` or `key` (HTTP bearer) with scope `view`

Answers of status.codes.all

| Status | Answer |
| --- | --- |
| 200 OK | JSON array of [`Code`](#shape-code) or null |

Errors of status.codes.all

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`account_mismatch`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`store_unavailable`](#errors), [`store_damaged`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

### `GET /api/status/components/{component}` status.component.get

One component

The component named by an id from GET /api/status, escaped as one path segment, with the facts of its kind. 404 not\_found for an id the configuration does not hold.

Access\: an API key with scope `view`

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `view` or `key` (HTTP bearer) with scope `view`

Parameters of status.component.get

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `component` | path | yes | string | `1` to `256` bytes | |

Answers of status.component.get

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`ComponentDetail`](#shape-componentdetail) |

Errors of status.component.get

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors), [`invalid_path`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`account_mismatch`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`store_unavailable`](#errors), [`store_damaged`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

### `GET /api/status` status.get

What is wrong, and what runs

Conditions is what is wrong now, the problems first\: the same that the metric seadex\_scout\_condition has at 1. Components has the state, reason and since of each part, with its arr failure where it has one, also while nothing is wrong, and notices what happened that you should know, such as a store restore of the last 7 days. Work is what the executor does now\: the running pass's id, kind, phase, step and start, and each queued request's id and kind.

Access\: an API key with scope `view`

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `view` or `key` (HTTP bearer) with scope `view`

Answers of status.get

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`Status`](#shape-status) |

Errors of status.get

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`account_mismatch`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`store_unavailable`](#errors), [`store_damaged`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

## Area `store`

A read-only check of the store, and a backup download, which needs a recent sign-in.

### `POST /api/store/verify` store.verify

Verify the store

Reads the whole store and lists each fault it finds, none in a sound one, repairing nothing. One verify runs at a time\: one sent while another runs answers 409 job\_running at once and changes nothing. It runs by itself every night after the backup.

Access\: an API key with scope `settings`

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `settings` or `key` (HTTP bearer) with scope `settings`

After a lost answer\: [`x-resend`](#sending-a-write-again) no client sends it again by itself

Parameters of store.verify

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `Wire-Version` | header | no | string | `3` to `13` characters; pattern `"^[1-9][0-9]{0,5}\\.(?:0\|[1-9][0-9]{0,5})$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. Required on a write by a signed-in session; a write with no principal may omit it. A request authenticated by anything but a session must omit it. A malformed value, or one naming another account, is refused account\_mismatch. |

Answers of store.verify

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`StoreVerify`](#shape-storeverify) |

Errors of store.verify

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`job_running`](#errors), [`wire_mismatch`](#errors), [`account_mismatch`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`store_unavailable`](#errors), [`store_damaged`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

## Area `tags`

Every SeaDex tag with its torrent count and state.

### `GET /api/tags/all` tags.all

SeaDex's tags

Every SeaDex tag with its torrent count and state, most used first, and each tag the filters name.

Access\: an API key with scope `view`

Credentials\: `session` (cookie `__Host-seadex_scout_session`) with scope `view` or `key` (HTTP bearer) with scope `view`

Answers of tags.all

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`Tags`](#shape-tags) |

Errors of tags.all

| Status | Codes |
| --- | --- |
| 400 Bad Request | [`idempotency_key_unsupported`](#errors), [`auth_mixed_credentials`](#errors), [`non_canonical_path`](#errors), [`forwarded_proto_required`](#errors) |
| 401 Unauthorized | [`auth_required`](#errors), [`auth_session_expired`](#errors), [`auth_invalid_credentials`](#errors), [`auth_key_invalid`](#errors) |
| 403 Forbidden | [`auth_right_required`](#errors), [`auth_https_required`](#errors), [`auth_forbidden`](#errors), [`host_not_allowed`](#errors), [`loopback_only`](#errors), [`cross_origin_refused`](#errors) |
| 404 Not Found | [`not_found`](#errors) |
| 405 Method Not Allowed | [`method_not_allowed`](#errors) |
| 409 Conflict | [`account_mismatch`](#errors) |
| 429 Too Many Requests | [`rate_limited`](#errors) |
| 500 Internal Server Error | [`internal_error`](#errors), [`internal_not_run`](#errors) |
| 502 Bad Gateway | [`outcome_unknown`](#errors) |
| 503 Service Unavailable | [`store_unavailable`](#errors), [`store_damaged`](#errors), [`accounts_unavailable`](#errors) |
| 507 Insufficient Storage | [`store_full`](#errors) |

## Errors

Every error code

| Code | Status | No effect | Before lookup | Adapter | Body | Remediation |
| --- | --- | --- | --- | --- | --- | --- |
| `account_mismatch` | 409 | yes | yes | | [the error envelope](#the-error-envelope) | Another account is signed in on this server now; reload, then act again as that account or sign in again. |
| `accounts_unavailable` | 503 | yes | yes | | [the error envelope](#the-error-envelope) | The service is unavailable. Try again shortly. |
| `address_hidden_by_proxy` | 422 | yes | no | `settingsapi` | [the error envelope](#the-error-envelope) | The proxy in front of the app hides the name it is opened by. Let it pass on the Host header, with its port, and save again. |
| `address_host` | 400 | yes | no | | [the error envelope](#the-error-envelope) | Write the address differently\: its host has to be a name or an IP address. |
| `address_malformed` | 400 | yes | no | | [the error envelope](#the-error-envelope) | Write the address differently\: write it in full, such as https\://nas.example\:8989/sonarr, or http\://192.168.1.20\:8989 where the app allows http, with only digits in the port, no space in it and an IPv6 address in brackets. |
| `address_needs_number` | 422 | yes | no | `settingsapi` | [the error envelope](#the-error-envelope) | Open the app by its number in your network, and take the address away there. |
| `address_old_name_missing` | 422 | yes | no | `settingsapi` | [the error envelope](#the-error-envelope) | Keep the old address among the other names. Remove it once nobody opens the app by it. |
| `address_opened_elsewhere` | 422 | yes | no | `settingsapi` | [the error envelope](#the-error-envelope) | Open the app under the new address, and save it there. |
| `address_path` | 400 | yes | no | | [the error envelope](#the-error-envelope) | Write the address differently\: its path must not hold a part that is . or .., a backslash or an encoded slash. |
| `address_port` | 400 | yes | no | | [the error envelope](#the-error-envelope) | Write the address differently\: its port has to be a number from 1 to 65535. |
| `address_query` | 400 | yes | no | | [the error envelope](#the-error-envelope) | Write the address differently\: it must not hold a ? or a \#. |
| `address_scheme` | 400 | yes | no | | [the error envelope](#the-error-envelope) | Write the address differently\: it has to begin with https\://, or with http\:// where the app allows that. |
| `address_shuts_this_page` | 422 | yes | no | `settingsapi` | [the error envelope](#the-error-envelope) | Keep the name you opened this page by, or open the app by another one and remove it there. |
| `address_torznab_query` | 400 | yes | no | | [the error envelope](#the-error-envelope) | Behind the ? it must not hold a key, a passkey, a space or a \#. |
| `address_user_info` | 400 | yes | no | | [the error envelope](#the-error-envelope) | Write the address differently\: move the user name and password out of the address, to their own setting, and write any other \@ as %40. |
| `auth_assertion_failed` | 401 | no | no | | [the error envelope](#the-error-envelope) | The passkey could not be verified. |
| `auth_breach_check_unavailable` | 503 | yes | no | | [the error envelope](#the-error-envelope) | The password check is unavailable. Try again shortly. |
| `auth_busy` | 503 | no | no | | [the error envelope](#the-error-envelope) | The server is busy. Try again shortly. |
| `auth_ceremony_invalid` | 401 | no | no | | [the error envelope](#the-error-envelope) | The passkey request expired. Try again. |
| `auth_code_invalid` | 401 | no | no | | [the error envelope](#the-error-envelope) | That code is not right. |
| `auth_cross_origin` | 403 | yes | no | | [the error envelope](#the-error-envelope) | Cross-origin requests are refused. |
| `auth_duplicate_credential` | 409 | yes | no | | [the error envelope](#the-error-envelope) | That passkey is already registered. |
| `auth_forbidden` | 403 | no | yes | | [the error envelope](#the-error-envelope) | This action is not allowed. |
| `auth_https_required` | 403 | yes | yes | | [the error envelope](#the-error-envelope) | This needs HTTPS. |
| `auth_invalid_credentials` | 401 | no | yes | | [the error envelope](#the-error-envelope) | The credentials are not valid. |
| `auth_key_invalid` | 401 | yes | yes | | [the error envelope](#the-error-envelope) | The API key is not valid. |
| `auth_key_label_taken` | 409 | yes | no | | [the error envelope](#the-error-envelope) | A key with this label already exists. |
| `auth_key_required` | 403 | yes | yes | | [the error envelope](#the-error-envelope) | This route needs an API key. |
| `auth_last_method` | 409 | no | no | | [the error envelope](#the-error-envelope) | The last sign-in method cannot be removed. |
| `auth_mixed_credentials` | 400 | yes | yes | | [the error envelope](#the-error-envelope) | Send one credential, a session cookie or an API key, not both. |
| `auth_not_discoverable` | 400 | yes | no | | [the error envelope](#the-error-envelope) | The authenticator did not create a passkey. |
| `auth_origin_refused` | 400 | yes | no | | [the error envelope](#the-error-envelope) | The request origin is refused. |
| `auth_passkeys_unavailable` | 400 | yes | no | | [the error envelope](#the-error-envelope) | Passkeys are not available. |
| `auth_password_owner_only` | 403 | yes | no | | [the error envelope](#the-error-envelope) | Only the owner may use a password here. |
| `auth_password_rejected` | 400 | yes | no | | [the error envelope](#the-error-envelope) | The password is not allowed. |
| `auth_recent_auth_required` | 403 | yes | yes | | [the error envelope](#the-error-envelope) | Confirm it is you to continue. |
| `auth_registration_closed` | 403 | yes | no | | [the error envelope](#the-error-envelope) | Sign-ups are closed. |
| `auth_registration_failed` | 400 | yes | no | | [the error envelope](#the-error-envelope) | The passkey could not be registered. |
| `auth_required` | 401 | yes | yes | | [the error envelope](#the-error-envelope) | Sign in to continue. |
| `auth_right_required` | 403 | yes | yes | | [the error envelope](#the-error-envelope) | A permission this needs is missing. |
| `auth_second_factor_required` | 403 | no | no | | [the error envelope](#the-error-envelope) | A second factor is required. |
| `auth_second_factor_unavailable` | 503 | no | no | | [the error envelope](#the-error-envelope) | The second factor cannot be checked right now. Try again later. |
| `auth_session_expired` | 401 | no | yes | | [the error envelope](#the-error-envelope) | Your session has ended. Sign in again. |
| `auth_setup_complete` | 409 | yes | no | | [the error envelope](#the-error-envelope) | Setup is already complete. |
| `auth_setup_refused` | 403 | yes | yes | | [the error envelope](#the-error-envelope) | Send the setup code that the app's command on the server prints. It works for one day, and the command prints a new one. After the setup, sign in instead. |
| `auth_setup_token_required` | 401 | yes | no | | [the error envelope](#the-error-envelope) | A setup token is required. |
| `auth_sso_only` | 403 | no | no | | [the error envelope](#the-error-envelope) | Use your organisation's sign-in. |
| `auth_token_invalid` | 401 | no | no | | [the error envelope](#the-error-envelope) | The link is not valid or has expired. |
| `auth_totp_disabled` | 403 | yes | no | | [the error envelope](#the-error-envelope) | Authenticator apps are turned off in this app. |
| `auth_unknown_credential` | 401 | no | no | | [the error envelope](#the-error-envelope) | That passkey is not registered. |
| `auth_unknown_right` | 400 | yes | no | | [the error envelope](#the-error-envelope) | This app has no such permission. |
| `auth_username_invalid` | 400 | yes | no | | [the error envelope](#the-error-envelope) | The username is not valid. |
| `auth_username_taken` | 409 | yes | no | | [the error envelope](#the-error-envelope) | The username is taken. |
| `backup_damaged` | 409 | yes | no | `backupapi` | [the error envelope](#the-error-envelope) | Choose another backup. This one cannot be read. |
| `backup_folder_closed` | 409 | yes | no | `backupapi` | [the error envelope](#the-error-envelope) | Let the app write into this folder, or choose another one. |
| `backup_folder_gone` | 409 | yes | no | `backupapi` | [the error envelope](#the-error-envelope) | Mount the folder for the backups again, or choose another one. |
| `backup_key_file_gone` | 409 | yes | no | | [the error envelope](#the-error-envelope) | Put the key file back first. A restart now would lose the key that seadex-scout still has. |
| `backup_newer` | 409 | yes | no | `backupapi` | [the error envelope](#the-error-envelope) | Update the app to the version that made this backup, or choose another one. |
| `backup_not_agreed` | 409 | yes | no | `backupapi` | [the error envelope](#the-error-envelope) | Ask the person about what the reason names, and send in agreed what the asks of this backup have for it. |
| `backup_older` | 409 | yes | no | `backupapi` | [the error envelope](#the-error-envelope) | Only the version from before the update goes back to this state. Install it, and use the command on the server. |
| `backup_other_app` | 409 | yes | no | `backupapi` | [the error envelope](#the-error-envelope) | Choose a backup that this app has made. |
| `backup_recent` | 429 | yes | no | `backupapi` | [the error envelope](#the-error-envelope) | Use the backup that was made a moment ago, or wait for the time that is given. |
| `backup_running` | 409 | yes | no | `backupapi` | [the error envelope](#the-error-envelope) | Wait until it is done. The state of the backups says when. |
| `backup_unknown` | 404 | yes | no | `backupapi` | [the error envelope](#the-error-envelope) | Read the list and the state of the backups again. |
| `bad_body` | 400 | yes | yes | | [the error envelope](#the-error-envelope) | Fix the request body as the fields describe, then resend it. |
| `bad_query` | 400 | yes | no | | [the error envelope](#the-error-envelope) | Fix the query parameters as the fields describe, then resend the request. |
| `bad_release_key` | 400 | yes | no | | [the error envelope](#the-error-envelope) | Send release\_key as 32 lowercase hexadecimal characters. |
| `body_too_large` | 413 | yes | yes | | [the error envelope](#the-error-envelope) | Send a smaller request body. |
| `cooldown_active` | 429 | yes | no | | [the error envelope](#the-error-envelope) | Wait for retry\_after\_ms; this action ran on this item recently. |
| `cross_origin_refused` | 403 | yes | yes | | [the error envelope](#the-error-envelope) | Send the request from a page served by this server's own origin. |
| `cursor_invalid` | 400 | yes | yes | | [the error envelope](#the-error-envelope) | Read the list again from its first page, without a cursor. |
| `duplicate_item` | 400 | yes | no | | [the error envelope](#the-error-envelope) | List each copy once. |
| `factors_owner_needs_one` | 422 | yes | no | `settingsapi` | [the error envelope](#the-error-envelope) | Let each owner set up an authenticator app first. A passkey does not work when the app is opened by a number. |
| `factors_yours_first` | 422 | yes | no | `settingsapi` | [the error envelope](#the-error-envelope) | Set up your own authenticator app first, then ask everybody for a second factor. |
| `feed_key_invalid` | 400 | yes | no | | [the error envelope](#the-error-envelope) | Name the key with 1 to 64 bytes once trimmed. |
| `feed_key_name_taken` | 409 | yes | no | | [the error envelope](#the-error-envelope) | Pick a name no other usable feed key has, ignoring case. |
| `finding_changed` | 409 | yes | no | | [the error envelope](#the-error-envelope) | Reload the entry; SeaDex's recommendation changed. |
| `forwarded_proto_required` | 400 | yes | yes | | [the error envelope](#the-error-envelope) | Set the proxy to replace X-Forwarded-Proto with the scheme its client used, as exactly one field, and to take credentials only over its client's HTTPS. |
| `held_limit` | 429 | yes | yes | | [the error envelope](#the-error-envelope) | Wait for an open request or stream to end, then retry. |
| `host_not_allowed` | 403 | yes | yes | | [the error envelope](#the-error-envelope) | Add this request's host name to ALLOWED\_HOSTS, or use a host name it lists. |
| `http11_required` | 426 | yes | yes | | [the error envelope](#the-error-envelope) | Retry over HTTP/1.1 or HTTP/2. |
| `idempotency_key_unsupported` | 400 | yes | yes | | [the error envelope](#the-error-envelope) | Resend without the Idempotency-Key header; this endpoint does not take one. |
| `if_match_invalid` | 400 | yes | yes | | [the error envelope](#the-error-envelope) | Send If-Match as the quoted tag a read of the row returned. |
| `if_match_required` | 428 | yes | yes | | [the error envelope](#the-error-envelope) | Read the row, then resend with If-Match set to the tag the read returned. |
| `internal_error` | 500 | no | no | | [the error envelope](#the-error-envelope) | The request may have run\: check its result before sending it again; if it fails again, report its request id. |
| `internal_not_run` | 500 | yes | yes | | [the error envelope](#the-error-envelope) | The server failed before running the request, and nothing ran. Retry it; if it fails again, report its request id. |
| `invalid_body` | 400 | yes | no | | [the error envelope](#the-error-envelope) | Fix the fields the error names, then send the request again. |
| `invalid_path` | 404 | yes | no | | [the error envelope](#the-error-envelope) | Check the path's values; nothing is served at them. |
| `job_running` | 409 | yes | no | | [the error envelope](#the-error-envelope) | Retry once the conflicting job finishes. |
| `loopback_only` | 403 | yes | yes | | [the error envelope](#the-error-envelope) | Call this endpoint from the server's own host. |
| `method_not_allowed` | 405 | no | no | | [the error envelope](#the-error-envelope) | Resend with a method the Allow header lists. |
| `non_canonical_path` | 400 | yes | yes | | [the error envelope](#the-error-envelope) | Resend the path exactly as the API documents it, with no empty, "." or ".." segment, written or percent-encoded, no percent-encoded "/" or "\\" inside a segment, and every byte but a letter, a digit and -.\_\~\!\$\&'()\*+,;=\:\@ percent-encoded. |
| `not_found` | 404 | yes | no | | [the error envelope](#the-error-envelope) | Check the path; nothing is served at it. |
| `nothing_to_dismiss` | 409 | yes | no | | [the error envelope](#the-error-envelope) | Reload the entry; it has no finding to dismiss. |
| `outcome_unknown` | 502 | no | no | | [the error envelope](#the-error-envelope) | The write may have been saved\: check its result once seadex-scout is back before you send it again. |
| `override_not_found` | 404 | yes | no | | [the error envelope](#the-error-envelope) | Read the overrides again\: this entry has none. |
| `overrides_invalid` | 400 | yes | no | | [the error envelope](#the-error-envelope) | Fix the records listed in fields and resend. |
| `overrides_too_large` | 413 | yes | no | | [the error envelope](#the-error-envelope) | Send an overrides.json file of at most 4 MiB. |
| `pass_not_found` | 404 | yes | no | | [the error envelope](#the-error-envelope) | The pass has ended or never existed; read GET /api/activity. |
| `pass_publishing` | 409 | yes | no | | [the error envelope](#the-error-envelope) | The pass is publishing, which a cancel does not stop; read GET /api/activity for its result. |
| `person_required` | 403 | yes | yes | | [the error envelope](#the-error-envelope) | This needs a person's signed-in session. |
| `queue_full` | 503 | yes | no | | [the error envelope](#the-error-envelope) | Retry after the running passes finish. |
| `rate_limited` | 429 | yes | yes | | [the error envelope](#the-error-envelope) | Wait for the Retry-After delay, then retry. |
| `right_missing` | 403 | yes | no | `settingsapi` | [the error envelope](#the-error-envelope) | Use a key that has the right which the message names, or make the call as somebody who has it. An owner can give it. |
| `sealing_key_unavailable` | 503 | yes | yes | | [the error envelope](#the-error-envelope) | Wait for the server's sealing key to load, then retry. |
| `secret_in_the_open` | 422 | yes | no | `settingsapi` | [the error envelope](#the-error-envelope) | Leave this entry out\: its name is that of a secret, and it would stand in every backup as plain text. |
| `secret_without_key` | 503 | yes | no | `settingsapi` | [the error envelope](#the-error-envelope) | The app runs without a key it can use, so it keeps no password. Put its key file right and start it again, or begin with a new key when the file is lost for good. A change that brings no new password can be saved now. |
| `settings_file_breaks_rule` | 422 | yes | no | `settingsapi` | [the error envelope](#the-error-envelope) | Change what breaks the rule in the app that has written the file, and take a new file from there. |
| `settings_file_foreign` | 422 | yes | no | `settingsapi` | [the error envelope](#the-error-envelope) | Choose a file of settings that this app has written. |
| `settings_file_newer` | 422 | yes | no | `settingsapi` | [the error envelope](#the-error-envelope) | Update this app to the version that has written the file, or to a newer one. Then bring the file in. |
| `settings_file_too_old` | 422 | yes | no | `settingsapi` | [the error envelope](#the-error-envelope) | Bring the file into a version of this app that can still read it, and take it away from there as a new file. |
| `stale_version` | 412 | yes | no | | [the error envelope](#the-error-envelope) | Read the row again, reapply the change, and resend with the new tag. |
| `store_damaged` | 503 | yes | no | | [the error envelope](#the-error-envelope) | The server cannot read its data. Restore a backup, then send the request again. |
| `store_full` | 507 | yes | no | | [the error envelope](#the-error-envelope) | The disk with the server's data is full. Free some space on it, then send the request again. |
| `store_unavailable` | 503 | yes | no | | [the error envelope](#the-error-envelope) | Wait for the server's data store to open, then retry. |
| `unsupported_media_type` | 415 | yes | yes | | [the error envelope](#the-error-envelope) | Send the body as JSON, with Content-Type\: application/json. |
| `upload_over_cap` | 413 | no | no | | [the error envelope](#the-error-envelope) | The body went over its cap while the request ran, so part of it may have taken effect. Read the result, then send a smaller body. |
| `wire_mismatch` | 409 | yes | yes | | [the error envelope](#the-error-envelope) | Reload the page, or update the program\: it was built for a version of the API this server does not have. |

## Shapes

### Shape `AccessDetail`

An answer may carry members not listed here; a client ignores them.

Members of AccessDetail

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `conditions` | array of [`Condition`](#shape-condition) or null | yes | |

### Shape `AccountView`

An answer may carry members not listed here; a client ignores them.

Members of AccountView

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `address_confirmed` | boolean | yes | |
| `created_at` | string | yes | at most `35` characters; pattern `"^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\\.[0-9]{1,9})?(?:Z\|[+-][0-9]{2}:[0-9]{2})$"`; format `"date-time"` |
| `display_name` | string | no | |
| `id` | integer | yes | `1` to `9007199254740991` |
| `oidc_linked` | boolean | yes | |
| `oidc_name` | string | no | |
| `owner` | boolean | yes | |
| `rights` | array of [`RightView`](#shape-rightview) or null | yes | |
| `username` | string | yes | |

### Shape `Action`

Type\: one of `"better_release"`, `"newer_revision"`, `"mixed_group_manual"`, `"unverifiable"`, `"incomplete"`, `"theoretical_best"`, `"none_at_best"`, `"none_filtered"`, `"none_unobtainable"`, `"none_not_judged"`

### Shape `Activity`

An answer may carry members not listed here; a client ignores them.

Members of Activity

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `build` | string | yes | |
| `items` | array of [`ActivityRow`](#shape-activityrow) or null | yes | |
| `next_cursor` | string | no | |
| `offset` | integer | yes | `0` to `999999999999999` |
| `prev_cursor` | string | no | |
| `seq` | integer | yes | `0` to `9007199254740991` |
| `total` | integer | yes | `0` to `999999999999999` |
| `totals` | [`ActivityTotals`](#shape-activitytotals) | no | |
| `wire` | integer | yes | `-9007199254740991` to `9007199254740991` |

### Shape `ActivityEntryView`

An answer may carry members not listed here; a client ignores them.

Members of ActivityEntryView

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `added` | array of string | no | |
| `at` | string | yes | at most `35` characters; pattern `"^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\\.[0-9]{1,9})?(?:Z\|[+-][0-9]{2}:[0-9]{2})$"`; format `"date-time"` |
| `browser_id` | string | no | |
| `by` | string | no | |
| `detail` | string | no | |
| `former_name` | string | no | |
| `ip` | string | no | |
| `key_id` | integer | no | `1` to `9007199254740991` |
| `key_suffix` | string | no | |
| `kind` | string | yes | |
| `label` | string | no | |
| `method` | string | no | |
| `new_browser` | boolean | no | |
| `occurred_at` | string | yes | at most `35` characters; pattern `"^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\\.[0-9]{1,9})?(?:Z\|[+-][0-9]{2}:[0-9]{2})$"`; format `"date-time"` |
| `passkey_id` | integer | no | `1` to `9007199254740991` |
| `removed` | array of string | no | |
| `seq` | integer | yes | `1` to `9007199254740991` |
| `session_ids` | array of string | no | |
| `user_agent` | string | no | |

### Shape `ActivityFilter`

Type\: one of `"pass"`, `"grab"`

### Shape `ActivityKind`

Type\: one of `"pass"`, `"grab"`

### Shape `ActivityRow`

An answer may carry members not listed here; a client ignores them.

Members of ActivityRow

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `grab` | [`GrabRecord`](#shape-grabrecord) | no | |
| `kind` | [`ActivityKind`](#shape-activitykind) | yes | |
| `run` | [`RunRow`](#shape-runrow) | no | |

### Shape `ActivityTotals`

An answer may carry members not listed here; a client ignores them.

Members of ActivityTotals

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `copies_removed` | integer | yes | `0` to `9007199254740991` |
| `grabs` | integer | yes | `0` to `9007199254740991` |

### Shape `ActivityView`

An answer may carry members not listed here; a client ignores them.

Members of ActivityView

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `entries` | array of [`ActivityEntryView`](#shape-activityentryview) or null | yes | |
| `failed_tries` | array of [`FailedTriesView`](#shape-failedtriesview) or null | yes | |

### Shape `Address`

An answer may carry members not listed here; a client ignores them.

Members of Address

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `address` | string | yes | at most `267` bytes |
| `aliases` | array of string or null | yes | `0` to `32` items |

### Shape `AddressInput`

A member not listed here is refused.

Members of AddressInput

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `address` | string | yes | at most `267` bytes |
| `aliases` | array of string or null | yes | `0` to `32` items |

### Shape `Arr`

Type\: one of `"sonarr"`, `"radarr"`

### Shape `ArrAPI`

Type\: one of `"v3"`, `"v5"`

### Shape `ArrConnection`

An answer may carry members not listed here; a client ignores them.

Members of ArrConnection

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `enabled` | boolean | yes | |
| `public_url` | string | yes | |
| `url` | string | yes | |

### Shape `ArrConnectionInput`

A member not listed here is refused.

Members of ArrConnectionInput

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `enabled` | boolean | yes | |
| `public_url` | string | yes | |
| `url` | string | yes | |

### Shape `ArrFailure`

Type\: one of [`ArrFailure.arr_changed`](#shape-arrfailurearr_changed), [`ArrFailure.arr_unsupported`](#shape-arrfailurearr_unsupported), [`ArrFailure.arr_unauthorized`](#shape-arrfailurearr_unauthorized), [`ArrFailure.arr_status`](#shape-arrfailurearr_status), [`ArrFailure.arr_bad_answer`](#shape-arrfailurearr_bad_answer), [`ArrFailure.arr_timeout`](#shape-arrfailurearr_timeout), [`ArrFailure.arr_unreachable`](#shape-arrfailurearr_unreachable), [`ArrFailure.arr_episodes_failed`](#shape-arrfailurearr_episodes_failed), [`ArrFailure.arr_not_sent`](#shape-arrfailurearr_not_sent) by `code`

### Shape `ArrFailure.arr_bad_answer`

An answer may carry members not listed here; a client ignores them.

Members of ArrFailure.arr\_bad\_answer

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `code` | `"arr_bad_answer"` | yes | |
| `sentence` | string | no | |

### Shape `ArrFailure.arr_changed`

An answer may carry members not listed here; a client ignores them.

Members of ArrFailure.arr\_changed

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `code` | `"arr_changed"` | yes | |

### Shape `ArrFailure.arr_episodes_failed`

An answer may carry members not listed here; a client ignores them.

Members of ArrFailure.arr\_episodes\_failed

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `code` | `"arr_episodes_failed"` | yes | |
| `failed` | integer | no | `0` to `9007199254740991` |
| `kept` | integer | no | `0` to `9007199254740991` |

### Shape `ArrFailure.arr_not_sent`

An answer may carry members not listed here; a client ignores them.

Members of ArrFailure.arr\_not\_sent

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `code` | `"arr_not_sent"` | yes | |
| `reason` | [`ArrFailureReason`](#shape-arrfailurereason) | no | |
| `until` | string | no | at most `35` characters; pattern `"^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\\.[0-9]{1,9})?(?:Z\|[+-][0-9]{2}:[0-9]{2})$"`; format `"date-time"` |

### Shape `ArrFailure.arr_status`

An answer may carry members not listed here; a client ignores them.

Members of ArrFailure.arr\_status

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `code` | `"arr_status"` | yes | |
| `detail` | string | no | |
| `sentence` | string | no | |
| `status` | integer | no | `-9007199254740991` to `9007199254740991` |
| `transient` | boolean | no | |

### Shape `ArrFailure.arr_timeout`

An answer may carry members not listed here; a client ignores them.

Members of ArrFailure.arr\_timeout

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `code` | `"arr_timeout"` | yes | |
| `deadline_ms` | integer | no | `0` to `9007199254740991` |
| `sentence` | string | no | |

### Shape `ArrFailure.arr_unauthorized`

An answer may carry members not listed here; a client ignores them.

Members of ArrFailure.arr\_unauthorized

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `code` | `"arr_unauthorized"` | yes | |
| `detail` | string | no | |
| `sentence` | string | no | |
| `status` | integer | no | `-9007199254740991` to `9007199254740991` |

### Shape `ArrFailure.arr_unreachable`

An answer may carry members not listed here; a client ignores them.

Members of ArrFailure.arr\_unreachable

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `cause` | [`UnreachableCause`](#shape-unreachablecause) | no | |
| `code` | `"arr_unreachable"` | yes | |
| `detail` | string | no | |
| `sentence` | string | no | |

### Shape `ArrFailure.arr_unsupported`

An answer may carry members not listed here; a client ignores them.

Members of ArrFailure.arr\_unsupported

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `app` | string | no | |
| `code` | `"arr_unsupported"` | yes | |
| `current` | string | no | |
| `reason` | [`ArrFailureReason`](#shape-arrfailurereason) | no | |
| `version` | string | no | |

### Shape `ArrFailureCode`

Type\: one of `"arr_changed"`, `"arr_unsupported"`, `"arr_unauthorized"`, `"arr_status"`, `"arr_bad_answer"`, `"arr_timeout"`, `"arr_unreachable"`, `"arr_episodes_failed"`, `"arr_not_sent"`

### Shape `ArrFailureReason`

Type\: one of `"v5_unreachable"`, `"unsupported_version"`, `"unknown_generation"`, `"wrong_app"`, `"not_api"`, `"no_version_header"`, `"unknown"`, `"upstream_held"`, `"upstream_cooling"`, `"upstream_credential_wait"`, `"upstream_credential_disabled"`, `"destination_refused"`, `"key_missing"`

### Shape `ArrItem`

An answer may carry members not listed here; a client ignores them.

Members of ArrItem

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `alt_titles` | array of string or null | yes | |
| `arr` | [`Arr`](#shape-arr) | yes | |
| `groups` | array of string or null | yes | |
| `has_file` | boolean | yes | |
| `id` | integer | yes | `-9007199254740991` to `9007199254740991` |
| `title` | string | yes | |
| `tmdb_id` | integer | no | `-9007199254740991` to `9007199254740991` |
| `tvdb_id` | integer | no | `-9007199254740991` to `9007199254740991` |
| `url` | string | no | |
| `year` | integer | no | `-9007199254740991` to `9007199254740991` |

### Shape `ArrSecrets`

A member not listed here is refused.

Members of ArrSecrets

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `api_key` | string | no | at most `4096` bytes; a secret, sent and never answered; format `"password"` |

### Shape `ArrTag`

An answer may carry members not listed here; a client ignores them.

Members of ArrTag

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `arrs` | array of [`Arr`](#shape-arr) or null | yes | |
| `label` | string | yes | |

### Shape `ArrTags`

An answer may carry members not listed here; a client ignores them.

Members of ArrTags

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `build` | string | yes | |
| `seq` | integer | yes | `0` to `9007199254740991` |
| `tags` | array of [`ArrTag`](#shape-arrtag) or null | yes | |
| `wire` | integer | yes | `-9007199254740991` to `9007199254740991` |

### Shape `ArrWalkDetail`

An answer may carry members not listed here; a client ignores them.

Members of ArrWalkDetail

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `unread` | array of [`UnreadSeries`](#shape-unreadseries) or null | yes | |
| `unread_more` | integer | yes | `0` to `9007199254740991` |

### Shape `Asked`

An answer may carry members not listed here; a client ignores them.

Members of Asked

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `asked` | string | yes | at most `35` characters; pattern `"^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\\.[0-9]{1,9})?(?:Z\|[+-][0-9]{2}:[0-9]{2})$"`; format `"date-time"` |

### Shape `Attempt`

An answer may carry members not listed here; a client ignores them.

Members of Attempt

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `attempt` | string | yes | `1` to `255` bytes |
| `began` | string | yes | at most `35` characters; pattern `"^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\\.[0-9]{1,9})?(?:Z\|[+-][0-9]{2}:[0-9]{2})$"`; format `"date-time"` |
| `ended` | string | no | at most `35` characters; pattern `"^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\\.[0-9]{1,9})?(?:Z\|[+-][0-9]{2}:[0-9]{2})$"`; format `"date-time"` |
| `failed` | [`Trouble`](#shape-trouble) | no | |
| `fields` | array of [`Fault`](#shape-fault) | no | |
| `run` | string | no | `1` to `255` bytes |
| `settings` | [`Imported`](#shape-imported) | no | |

### Shape `AuthenticationResponseJSON`

A member not listed here is refused.

Members of AuthenticationResponseJSON

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `authenticatorAttachment` | string | no | |
| `clientExtensionResults` | any JSON value | yes | |
| `id` | string | yes | |
| `rawId` | string | yes | |
| `response` | [`AuthenticatorAssertionResponseJSON`](#shape-authenticatorassertionresponsejson) | yes | |
| `type` | string | yes | |

### Shape `AuthenticatorAssertionResponseJSON`

A member not listed here is refused.

Members of AuthenticatorAssertionResponseJSON

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `authenticatorData` | string | yes | |
| `clientDataJSON` | string | yes | |
| `signature` | string | yes | |
| `userHandle` | string | no | |

### Shape `AuthenticatorAttestationResponseJSON`

A member not listed here is refused.

Members of AuthenticatorAttestationResponseJSON

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `attestationObject` | string | yes | |
| `authenticatorData` | string | no | |
| `clientDataJSON` | string | yes | |
| `publicKey` | string | no | |
| `publicKeyAlgorithm` | integer | no | `-2147483648` to `2147483647` |
| `transports` | array of string or null | no | |

### Shape `Back`

A member not listed here is refused.

Members of Back

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `agreed` | array of string or null | no | |
| `state` | string | yes | `1` to `255` bytes |
| `wish` | string | no | `16` to `64` bytes |

### Shape `BackupChange`

An answer may carry members not listed here; a client ignores them.

Members of BackupChange

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `asked` | string | yes | at most `35` characters; pattern `"^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\\.[0-9]{1,9})?(?:Z\|[+-][0-9]{2}:[0-9]{2})$"`; format `"date-time"` |
| `by` | string | yes | |
| `ended` | string | no | at most `35` characters; pattern `"^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\\.[0-9]{1,9})?(?:Z\|[+-][0-9]{2}:[0-9]{2})$"`; format `"date-time"` |
| `file` | string | no | |
| `refused` | [`BackupOutcome`](#shape-backupoutcome) | no | |
| `run` | string | no | `1` to `255` bytes |
| `state` | string | no | `1` to `255` bytes |
| `wish` | string | no | `16` to `64` bytes |

### Shape `BackupCondition`

Type\: one of `"backup_folder_gone"`, `"backup_failed"`, `"backup_late"`, `"backup_old_stay"`

### Shape `BackupOutcome`

Type\: one of `"too_late"`, `"cut_short"`, `"unknown"`, `"newer"`, `"older"`, `"damaged"`, `"foreign"`, `"today_unreadable"`, `"no_room"`, `"folder_gone"`, `"withdrawn"`, `"failed"`

### Shape `BackupRun`

An answer may carry members not listed here; a client ignores them.

Members of BackupRun

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `asks` | array of string or null | yes | |
| `by` | string | yes | |
| `counts` | map of string to integer or null | yes | |
| `files` | array of [`File`](#shape-file) or null | yes | |
| `made` | string | yes | at most `35` characters; pattern `"^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\\.[0-9]{1,9})?(?:Z\|[+-][0-9]{2}:[0-9]{2})$"`; format `"date-time"` |
| `missing` | array of string or null | yes | |
| `refused` | [`Refused`](#shape-refused) | no | |
| `run` | string | yes | `1` to `255` bytes |
| `unchanged_since` | string | yes | at most `35` characters; pattern `"^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\\.[0-9]{1,9})?(?:Z\|[+-][0-9]{2}:[0-9]{2})$"`; format `"date-time"` |
| `version` | string | yes | |
| `why` | [`Why`](#shape-why) | yes | |
| `without` | array of string or null | yes | |

### Shape `BackupSettings`

An answer may carry members not listed here; a client ignores them.

Members of BackupSettings

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `by_hand` | integer | yes | `0` to `1000` |
| `by_key` | integer | yes | `0` to `1000` |
| `hour` | integer | yes | `0` to `23` |
| `nightly` | integer | yes | `0` to `1000` |

### Shape `BackupSettingsInput`

A member not listed here is refused.

Members of BackupSettingsInput

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `by_hand` | integer | yes | `0` to `1000` |
| `by_key` | integer | yes | `0` to `1000` |
| `hour` | integer | yes | `0` to `23` |
| `nightly` | integer | yes | `0` to `1000` |

### Shape `BackupState`

An answer may carry members not listed here; a client ignores them.

Members of BackupState

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `change` | [`BackupChange`](#shape-backupchange) | no | |
| `conditions` | array of [`BackupCondition`](#shape-backupcondition) or null | yes | |
| `counts` | map of string to integer or null | yes | |
| `last_failed` | string | no | at most `35` characters; pattern `"^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\\.[0-9]{1,9})?(?:Z\|[+-][0-9]{2}:[0-9]{2})$"`; format `"date-time"` |
| `last_good` | string | no | at most `35` characters; pattern `"^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\\.[0-9]{1,9})?(?:Z\|[+-][0-9]{2}:[0-9]{2})$"`; format `"date-time"` |
| `restart_note` | string | no | |
| `running` | string | no | at most `35` characters; pattern `"^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\\.[0-9]{1,9})?(?:Z\|[+-][0-9]{2}:[0-9]{2})$"`; format `"date-time"` |
| `time_zone` | string | no | |

### Shape `Bootstrap`

An answer may carry members not listed here; a client ignores them.

Members of Bootstrap

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `build` | string | yes | |
| `deadline_at` | string | no | at most `35` characters; pattern `"^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\\.[0-9]{1,9})?(?:Z\|[+-][0-9]{2}:[0-9]{2})$"`; format `"date-time"` |
| `display` | [`Display`](#shape-display) | yes | |
| `last_seen` | [`LastSeen`](#shape-lastseen) | yes | |
| `public_origin` | string | yes | |
| `seq` | integer | yes | `0` to `9007199254740991` |
| `wire` | integer | yes | `-9007199254740991` to `9007199254740991` |

### Shape `BrowserView`

An answer may carry members not listed here; a client ignores them.

Members of BrowserView

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `current` | boolean | yes | |
| `first_used` | string | yes | at most `35` characters; pattern `"^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\\.[0-9]{1,9})?(?:Z\|[+-][0-9]{2}:[0-9]{2})$"`; format `"date-time"` |
| `id` | string | yes | |
| `last_ip` | string | no | |
| `last_used` | string | yes | at most `35` characters; pattern `"^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\\.[0-9]{1,9})?(?:Z\|[+-][0-9]{2}:[0-9]{2})$"`; format `"date-time"` |
| `signed_in` | boolean | yes | |
| `user_agent` | string | no | |

### Shape `CallCause`

Type\: one of `"dns"`, `"refused"`, `"reset"`, `"timeout"`, `"tls"`, `"too_large"`

### Shape `CallFailure`

An answer may carry members not listed here; a client ignores them.

Members of CallFailure

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `cause` | [`CallCause`](#shape-callcause) | no | |
| `sentence` | string | yes | |

### Shape `CancelState`

Type\: one of `"dropped"`, `"stopping"`

### Shape `CeremonyResponse`

An answer may carry members not listed here; a client ignores them.

Members of CeremonyResponse

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `ceremony` | string | yes | |
| `public_key` | any JSON value | yes | |

### Shape `Change`

An answer may carry members not listed here; a client ignores them.

Members of Change

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `at` | string | yes | at most `35` characters; pattern `"^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\\.[0-9]{1,9})?(?:Z\|[+-][0-9]{2}:[0-9]{2})$"`; format `"date-time"` |
| `by` | string | yes | |
| `fields` | array of string or null | yes | |
| `id` | string | yes | |
| `section` | string | yes | |

### Shape `ChangedTable`

An answer may carry members not listed here; a client ignores them.

Members of ChangedTable

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `added` | integer | yes | `0` to `9007199254740991` |
| `name` | string | yes | |
| `removed` | integer | yes | `0` to `9007199254740991` |

### Shape `Checked`

An answer may carry members not listed here; a client ignores them.

Members of Checked

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `fields` | map of string to [`CheckedField`](#shape-checkedfield) or null | yes | |
| `warnings` | array of [`CheckedWarning`](#shape-checkedwarning) or null | yes | |

### Shape `CheckedField`

An answer may carry members not listed here; a client ignores them.

Members of CheckedField

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `closed` | array of [`ClosedValue`](#shape-closedvalue) | no | |
| `code` | string | no | |
| `range` | [`EnvelopeRange`](#shape-enveloperange) | no | |

### Shape `CheckedFile`

An answer may carry members not listed here; a client ignores them.

Members of CheckedFile

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `absent` | array of string or null | yes | |
| `after` | map of string to any JSON value or null | yes | |
| `changed` | map of string to array of string or null or null | yes | |
| `fields` | map of string to [`CheckedField`](#shape-checkedfield) or null | yes | |
| `kept` | array of string or null | yes | |
| `secrets_missing` | array of string or null | yes | |
| `sections` | array of string or null | yes | |
| `tables` | array of [`ChangedTable`](#shape-changedtable) or null | yes | |
| `tag` | string | yes | |
| `unknown` | map of string to integer or null | yes | |
| `warnings` | array of [`CheckedWarning`](#shape-checkedwarning) or null | yes | |

### Shape `CheckedWarning`

An answer may carry members not listed here; a client ignores them.

Members of CheckedWarning

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `code` | string | yes | |
| `count` | integer | no | `-2147483648` to `2147483647` |
| `field` | string | no | |
| `oldest_at` | string | no | at most `35` characters; pattern `"^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\\.[0-9]{1,9})?(?:Z\|[+-][0-9]{2}:[0-9]{2})$"`; format `"date-time"` |

### Shape `Checks`

An answer may carry members not listed here; a client ignores them.

Members of Checks

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `keep_days` | integer | yes | `7` to `1096` |
| `quick_interval_minutes` | integer | yes | `15` to `43200` |
| `trigger_only` | boolean | yes | |

### Shape `ChecksInput`

A member not listed here is refused.

Members of ChecksInput

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `keep_days` | integer | yes | `7` to `1096` |
| `quick_interval_minutes` | integer | yes | `15` to `43200` |
| `trigger_only` | boolean | yes | |

### Shape `ClosedValue`

An answer may carry members not listed here; a client ignores them.

Members of ClosedValue

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `code` | string | yes | |
| `value` | any JSON value | yes | |

### Shape `Code`

An answer may carry members not listed here; a client ignores them.

Members of Code

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `facts` | array of [`FactSpec`](#shape-factspec) or null | yes | |
| `level` | [`Level`](#shape-level) | yes | |
| `meaning` | string | yes | |
| `name` | string | yes | |
| `seen` | boolean | yes | |
| `subject` | string | no | |
| `urgent` | boolean | yes | |

### Shape `CodeRequest`

A member not listed here is refused.

Members of CodeRequest

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `code` | string | yes | |
| `ticket` | string | yes | |

### Shape `Column`

Type\: one of `"action"`, `"arr"`, `"group"`, `"monitored"`, `"scope"`, `"since"`, `"size"`, `"title"`, `"verdict"`

### Shape `Component`

An answer may carry members not listed here; a client ignores them.

Members of Component

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `arr` | [`Arr`](#shape-arr) | no | |
| `call` | [`CallFailure`](#shape-callfailure) | no | |
| `condition` | string | no | |
| `failure` | [`ArrFailure`](#shape-arrfailure) | no | |
| `gate` | [`GateState`](#shape-gatestate) | no | |
| `id` | string | yes | |
| `kind` | [`ComponentKind`](#shape-componentkind) | yes | |
| `reason` | string | no | |
| `since` | string | no | at most `35` characters; pattern `"^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\\.[0-9]{1,9})?(?:Z\|[+-][0-9]{2}:[0-9]{2})$"`; format `"date-time"` |
| `state` | [`HealthState`](#shape-healthstate) | yes | |

### Shape `ComponentDetail`

An answer may carry members not listed here; a client ignores them.

Members of ComponentDetail

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `access` | [`AccessDetail`](#shape-accessdetail) | no | |
| `build` | string | yes | |
| `component` | [`Component`](#shape-component) | yes | |
| `credentials` | [`CredentialsDetail`](#shape-credentialsdetail) | no | |
| `prowlarr` | [`ProwlarrDetail`](#shape-prowlarrdetail) | no | |
| `seq` | integer | yes | `0` to `9007199254740991` |
| `store` | [`StoreDetail`](#shape-storedetail) | no | |
| `walk` | [`ArrWalkDetail`](#shape-arrwalkdetail) | no | |
| `wire` | integer | yes | `-9007199254740991` to `9007199254740991` |

### Shape `ComponentKind`

Type\: one of `"scout"`, `"arr"`, `"arr_watch"`, `"seadex"`, `"anilist"`, `"mapping"`, `"indexer"`, `"prowlarr"`, `"store"`, `"credentials"`, `"access"`

### Shape `Condition`

An answer may carry members not listed here; a client ignores them.

Members of Condition

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `code` | string | yes | |
| `facts` | [`Facts`](#shape-facts) | no | |
| `id` | string | yes | |
| `level` | [`Level`](#shape-level) | yes | |
| `seen` | string | no | at most `35` characters; pattern `"^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\\.[0-9]{1,9})?(?:Z\|[+-][0-9]{2}:[0-9]{2})$"`; format `"date-time"` |
| `since` | string | yes | at most `35` characters; pattern `"^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\\.[0-9]{1,9})?(?:Z\|[+-][0-9]{2}:[0-9]{2})$"`; format `"date-time"` |

### Shape `ConditionCode`

Type\: one of `"pass_failed"`, `"deadline_passed"`, `"full_check_stale"`, `"walk_failed"`, `"arr_unavailable"`, `"library_walk_partial"`, `"library_walk_empty"`, `"prowlarr_key_missing"`, `"no_feed_key"`, `"seadex_unreachable"`, `"seadex_catalogue_fetch_failing"`, `"seadex_window_oversize"`, `"anilist_lookups_failing"`, `"mapping_stale"`, `"secret_rejected"`, `"store_unreadable"`, `"store_format"`, `"store_update_failed"`, `"store_lost"`, `"store_end_unknown"`, `"store_gone"`, `"store_damaged"`, `"store_saves_failing"`, `"store_limit_reached"`, `"store_limit_near"`, `"store_disk_low"`, `"store_log_long"`, `"backup_folder_gone"`, `"backup_failed"`, `"backup_late"`, `"backup_old_stay"`, `"settings_unconfirmed"`, `"settings_invalid"`, `"tls_root_expiring"`, `"tls_reissue_failed"`, `"tls_leaf_file_unwritten"`, `"tls_candidate_root_invalid"`, `"trusted_proxies_refused"`, `"trusted_proxies_unverifiable"`, `"host_list_refused"`, `"host_list_empty"`, `"host_setting_refused"`, `"key_file_missing"`, `"key_file_foreign"`, `"key_file_older"`, `"key_file_unusable"`, `"key_file_gone"`, `"accounts_unavailable"`, or a value a later version adds

### Shape `ConnectionCheck`

Type\: one of [`ConnectionCheck.connected`](#shape-connectioncheckconnected), [`ConnectionCheck.failed`](#shape-connectioncheckfailed) by `outcome`

### Shape `ConnectionCheck.connected`

An answer may carry members not listed here; a client ignores them.

Members of ConnectionCheck.connected

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `anime_ids` | boolean | no | |
| `api` | [`ArrAPI`](#shape-arrapi) | yes | |
| `arr` | [`Arr`](#shape-arr) | yes | |
| `items` | integer | no | `0` to `9007199254740991` |
| `list_failure` | [`ArrFailure`](#shape-arrfailure) | no | |
| `outcome` | `"connected"` | yes | |
| `version` | string | yes | |

### Shape `ConnectionCheck.failed`

An answer may carry members not listed here; a client ignores them.

Members of ConnectionCheck.failed

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `arr` | [`Arr`](#shape-arr) | yes | |
| `failure` | [`ArrFailure`](#shape-arrfailure) | yes | |
| `outcome` | `"failed"` | yes | |
| `reason` | [`ConnectionReason`](#shape-connectionreason) | no | |

### Shape `ConnectionOutcome`

Type\: one of `"connected"`, `"failed"`

### Shape `ConnectionReason`

Type\: one of `"key"`, `"base_path"`, `"url"`, `"wrong_app"`, `"unsupported"`, `"not_arr_api"`, `"server"`

### Shape `Copy`

An answer may carry members not listed here; a client ignores them.

Members of Copy

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `action` | [`Action`](#shape-action) | no | |
| `action_reason` | string | no | |
| `al_id` | integer | yes | `1` to `2147483647` |
| `alt_titles` | array of string or null | yes | |
| `approx` | boolean | yes | |
| `arr` | [`Arr`](#shape-arr) | yes | |
| `baseline` | boolean | yes | |
| `by_size` | boolean | yes | |
| `filter` | string | no | |
| `grab` | [`GrabRecord`](#shape-grabrecord) | no | |
| `hidden_animebytes` | integer | no | `0` to `9007199254740991` |
| `hidden_reason` | [`HiddenReason`](#shape-hiddenreason) | no | |
| `holds` | [`Holds`](#shape-holds) | yes | |
| `id` | string | yes | |
| `item` | integer | yes | `-9007199254740991` to `9007199254740991` |
| `kept_from` | string | no | at most `35` characters; pattern `"^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\\.[0-9]{1,9})?(?:Z\|[+-][0-9]{2}:[0-9]{2})$"`; format `"date-time"` |
| `kept_reason` | string | no | |
| `last_change` | [`LastChange`](#shape-lastchange) | yes | |
| `matched_by` | [`MatchedBy`](#shape-matchedby) | no | |
| `monitored` | boolean | no | |
| `numbering` | [`Numbering`](#shape-numbering) | no | |
| `order_name` | string | no | |
| `place_cause` | [`PlaceCause`](#shape-placecause) | no | |
| `release_key` | string | no | |
| `releases` | array of [`CopyRelease`](#shape-copyrelease) or null | yes | |
| `scope` | [`CopyScope`](#shape-copyscope) | yes | |
| `seadex` | array of [`SeaDexRelease`](#shape-seadexrelease) or null | yes | |
| `series_anilist_ids` | array of integer | no | |
| `shape` | [`CopyShape`](#shape-copyshape) | yes | |
| `stale_inputs` | string | no | at most `35` characters; pattern `"^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\\.[0-9]{1,9})?(?:Z\|[+-][0-9]{2}:[0-9]{2})$"`; format `"date-time"` |
| `state_seq` | integer | yes | `0` to `9007199254740991` |
| `state_since` | string | yes | at most `35` characters; pattern `"^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\\.[0-9]{1,9})?(?:Z\|[+-][0-9]{2}:[0-9]{2})$"`; format `"date-time"` |
| `tier` | string | no | |
| `title` | string | yes | |
| `upgrade` | [`CopyUpgrade`](#shape-copyupgrade) | no | |
| `verdict` | [`Verdict`](#shape-verdict) | no | |
| `version` | integer | yes | `0` to `9007199254740991` |
| `withheld` | string | no | |
| `year` | integer | no | `-9007199254740991` to `9007199254740991` |

### Shape `CopyChecked`

Type\: one of [`CopyChecked.same`](#shape-copycheckedsame), [`CopyChecked.updated`](#shape-copycheckedupdated), [`CopyChecked.gone`](#shape-copycheckedgone), [`CopyChecked.error`](#shape-copycheckederror) by `answer`

### Shape `CopyChecked.error`

An answer may carry members not listed here; a client ignores them.

Members of CopyChecked.error

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `answer` | `"error"` | yes | |
| `arr` | [`Arr`](#shape-arr) | yes | |
| `failure` | [`ArrFailure`](#shape-arrfailure) | yes | |

### Shape `CopyChecked.gone`

An answer may carry members not listed here; a client ignores them.

Members of CopyChecked.gone

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `answer` | `"gone"` | yes | |
| `arr` | [`Arr`](#shape-arr) | yes | |

### Shape `CopyChecked.same`

An answer may carry members not listed here; a client ignores them.

Members of CopyChecked.same

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `answer` | `"same"` | yes | |
| `arr` | [`Arr`](#shape-arr) | yes | |

### Shape `CopyChecked.updated`

An answer may carry members not listed here; a client ignores them.

Members of CopyChecked.updated

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `answer` | `"updated"` | yes | |
| `arr` | [`Arr`](#shape-arr) | yes | |
| `item` | [`ArrItem`](#shape-arritem) | no | |

### Shape `CopyDismissal`

An answer may carry members not listed here; a client ignores them.

Members of CopyDismissal

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `action` | [`Action`](#shape-action) | no | |
| `at` | string | yes | at most `35` characters; pattern `"^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\\.[0-9]{1,9})?(?:Z\|[+-][0-9]{2}:[0-9]{2})$"`; format `"date-time"` |
| `held_groups` | array of string or null | yes | |
| `release_key` | string | yes | |

### Shape `CopyGrabs`

An answer may carry members not listed here; a client ignores them.

Members of CopyGrabs

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `arr` | [`Arr`](#shape-arr) | yes | |
| `records` | array of [`GrabRecord`](#shape-grabrecord) or null | yes | |

### Shape `CopyHistory`

An answer may carry members not listed here; a client ignores them.

Members of CopyHistory

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `arr` | [`Arr`](#shape-arr) | yes | |
| `history_unavailable` | boolean | yes | |
| `records` | array of [`GrabRecord`](#shape-grabrecord) or null | yes | |

### Shape `CopyJudgement`

An answer may carry members not listed here; a client ignores them.

Members of CopyJudgement

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `action` | [`Action`](#shape-action) | no | |
| `hidden_reason` | [`HiddenReason`](#shape-hiddenreason) | no | |
| `item` | integer | yes | `-9007199254740991` to `9007199254740991` |
| `matched_by` | [`MatchedBy`](#shape-matchedby) | no | |
| `place_cause` | [`PlaceCause`](#shape-placecause) | no | |
| `scope` | [`CopyScope`](#shape-copyscope) | yes | |
| `shape` | [`CopyShape`](#shape-copyshape) | yes | |
| `verdict` | [`Verdict`](#shape-verdict) | no | |
| `withheld` | string | no | |

### Shape `CopyPreview`

An answer may carry members not listed here; a client ignores them.

Members of CopyPreview

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `after` | [`CopyJudgement`](#shape-copyjudgement) | no | |
| `arr` | [`Arr`](#shape-arr) | yes | |
| `before` | [`CopyJudgement`](#shape-copyjudgement) | no | |

### Shape `CopyRelease`

An answer may carry members not listed here; a client ignores them.

Members of CopyRelease

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `category` | integer | no | `-9007199254740991` to `9007199254740991` |
| `release_key` | string | yes | |
| `title` | string | no | |
| `withheld` | string | no | |

### Shape `CopyScope`

An answer may carry members not listed here; a client ignores them.

Members of CopyScope

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `episodes` | array of [`EpisodeRef`](#shape-episoderef) | no | |
| `kind` | [`Scope`](#shape-scope) | no | |
| `missing` | array of [`EpisodeRef`](#shape-episoderef) | no | |
| `of` | integer | no | `0` to `9007199254740991` |
| `placed` | integer | no | `0` to `9007199254740991` |
| `season` | integer | no | `-9007199254740991` to `9007199254740991` |

### Shape `CopyShape`

Type\: one of `"judged"`, `"hidden"`, `"kept"`

### Shape `CopyUpgrade`

An answer may carry members not listed here; a client ignores them.

Members of CopyUpgrade

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `bytes` | integer | no | `0` to `9007199254740991` |
| `current_bytes` | integer | no | `0` to `9007199254740991` |
| `dual_audio` | boolean | yes | |
| `group` | string | yes | |
| `kind` | string | no | |
| `resolution` | string | no | |
| `revision` | string | no | |
| `tracker` | string | yes | |
| `url` | string | no | |

### Shape `CredentialParameter`

An answer may carry members not listed here; a client ignores them.

Members of CredentialParameter

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `alg` | integer | yes | `-2147483648` to `2147483647` |
| `type` | string | yes | |

### Shape `CredentialSecret`

An answer may carry members not listed here; a client ignores them.

Members of CredentialSecret

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `disable` | [`GateDisable`](#shape-gatedisable) | no | |
| `disabled_at` | string | no | at most `35` characters; pattern `"^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\\.[0-9]{1,9})?(?:Z\|[+-][0-9]{2}:[0-9]{2})$"`; format `"date-time"` |
| `not_in_use` | boolean | no | |
| `secret` | string | yes | |
| `section` | string | yes | |
| `state` | [`SecretState`](#shape-secretstate) | yes | |
| `status` | integer | no | `-9007199254740991` to `9007199254740991` |
| `until` | string | no | at most `35` characters; pattern `"^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\\.[0-9]{1,9})?(?:Z\|[+-][0-9]{2}:[0-9]{2})$"`; format `"date-time"` |
| `upstream` | string | no | |
| `verdict` | [`KeyVerdict`](#shape-keyverdict) | no | |

### Shape `CredentialSetResponse`

An answer may carry members not listed here; a client ignores them.

Members of CredentialSetResponse

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `recovery_code` | string | no | |

### Shape `CredentialsDetail`

An answer may carry members not listed here; a client ignores them.

Members of CredentialsDetail

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `feed_refused` | integer | yes | `0` to `9007199254740991` |
| `feed_refused_at` | string | no | at most `35` characters; pattern `"^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\\.[0-9]{1,9})?(?:Z\|[+-][0-9]{2}:[0-9]{2})$"`; format `"date-time"` |
| `secrets` | array of [`CredentialSecret`](#shape-credentialsecret) or null | yes | |

### Shape `CurrentCondition`

An answer may carry members not listed here; a client ignores them.

Members of CurrentCondition

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `code` | [`ConditionCode`](#shape-conditioncode) | yes | |
| `facts` | [`Facts`](#shape-facts) | no | |
| `id` | string | yes | |
| `level` | [`Level`](#shape-level) | yes | |
| `seen` | string | no | at most `35` characters; pattern `"^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\\.[0-9]{1,9})?(?:Z\|[+-][0-9]{2}:[0-9]{2})$"`; format `"date-time"` |
| `since` | string | yes | at most `35` characters; pattern `"^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\\.[0-9]{1,9})?(?:Z\|[+-][0-9]{2}:[0-9]{2})$"`; format `"date-time"` |

### Shape `CurrentSessionView`

An answer may carry members not listed here; a client ignores them.

Members of CurrentSessionView

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `absolute_deadline` | string | no | at most `35` characters; pattern `"^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\\.[0-9]{1,9})?(?:Z\|[+-][0-9]{2}:[0-9]{2})$"`; format `"date-time"` |
| `auth_time` | string | no | at most `35` characters; pattern `"^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\\.[0-9]{1,9})?(?:Z\|[+-][0-9]{2}:[0-9]{2})$"`; format `"date-time"` |
| `id` | string | yes | |
| `idle_deadline` | string | yes | at most `35` characters; pattern `"^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\\.[0-9]{1,9})?(?:Z\|[+-][0-9]{2}:[0-9]{2})$"`; format `"date-time"` |
| `method` | string | yes | |
| `step_up_time` | string | no | at most `35` characters; pattern `"^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\\.[0-9]{1,9})?(?:Z\|[+-][0-9]{2}:[0-9]{2})$"`; format `"date-time"` |
| `trusted_device` | boolean | yes | |

### Shape `Dismissal`

An answer may carry members not listed here; a client ignores them.

Members of Dismissal

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `action` | [`Action`](#shape-action) | no | |
| `al_id` | integer | yes | `1` to `2147483647` |
| `arr` | [`Arr`](#shape-arr) | yes | |
| `at` | string | yes | at most `35` characters; pattern `"^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\\.[0-9]{1,9})?(?:Z\|[+-][0-9]{2}:[0-9]{2})$"`; format `"date-time"` |
| `groups` | array of string or null | yes | |
| `id` | string | yes | |
| `release_key` | string | yes | |

### Shape `DismissalBulkClear`

A member not listed here is refused.

Members of DismissalBulkClear

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `items` | array of [`RestoreItem`](#shape-restoreitem) | yes | `1` to `500` items |

### Shape `DismissalBulkResult`

An answer may carry members not listed here; a client ignores them.

Members of DismissalBulkResult

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `items` | array of [`DismissalResult`](#shape-dismissalresult) or null | yes | |
| `skipped` | integer | yes | `0` to `9007199254740991` |

### Shape `DismissalBulkSet`

A member not listed here is refused.

Members of DismissalBulkSet

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `items` | array of [`DismissalItem`](#shape-dismissalitem) | yes | `1` to `500` items |

### Shape `DismissalItem`

A member not listed here is refused.

Members of DismissalItem

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `al_id` | integer | yes | `1` to `2147483647` |
| `arr` | [`Arr`](#shape-arr) | yes | |
| `release_key` | string | yes | exactly `32` bytes |

### Shape `DismissalOutcome`

Type\: one of `"dismissed"`, `"restored"`, `"changed"`, `"nothing_to_dismiss"`, `"not_found"`

### Shape `DismissalResult`

An answer may carry members not listed here; a client ignores them.

Members of DismissalResult

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `al_id` | integer | yes | `1` to `2147483647` |
| `arr` | [`Arr`](#shape-arr) | yes | |
| `outcome` | [`DismissalOutcome`](#shape-dismissaloutcome) | yes | |

### Shape `DismissalSet`

A member not listed here is refused.

Members of DismissalSet

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `release_key` | string | yes | exactly `32` bytes |

### Shape `Display`

An answer may carry members not listed here; a client ignores them.

Members of Display

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `columns` | array of [`Column`](#shape-column) or null | yes | |
| `include_alt_upgrades` | boolean | yes | |
| `shortcuts_off` | boolean | yes | |

### Shape `DisplayInput`

A member not listed here is refused.

Members of DisplayInput

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `columns` | array of [`Column`](#shape-column) or null | yes | |
| `include_alt_upgrades` | boolean | yes | |
| `shortcuts_off` | boolean | yes | |

### Shape `Effect`

Type\: one of `"deletes"`, `"trusts"`, `"shares"`, `"starts"`

### Shape `EnrolledResponse`

An answer may carry members not listed here; a client ignores them.

Members of EnrolledResponse

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `recovery_code` | string | no | |
| `session_id` | string | yes | |
| `user` | [`AccountView`](#shape-accountview) | yes | |

### Shape `EnrolmentOutcome`

An answer may carry members not listed here; a client ignores them.

Members of EnrolmentOutcome

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `credential_set` | [`CredentialSetResponse`](#shape-credentialsetresponse) | no | |
| `recovery_code` | string | no | |
| `signed_in` | [`EnrolledResponse`](#shape-enrolledresponse) | no | |
| `waiting_approval` | boolean | no | |

### Shape `Entry`

An answer may carry members not listed here; a client ignores them.

Members of Entry

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `al_id` | integer | yes | `1` to `2147483647` |
| `build` | string | yes | |
| `copies` | array of [`Copy`](#shape-copy) or null | yes | |
| `dismissals` | array of [`Dismissal`](#shape-dismissal) or null | yes | |
| `grabs` | array of [`CopyGrabs`](#shape-copygrabs) or null | yes | |
| `items` | array of [`ArrItem`](#shape-arritem) or null | yes | |
| `mapping` | [`Mapping`](#shape-mapping) | no | |
| `override` | [`Override`](#shape-override) | no | |
| `override_tag` | string | yes | |
| `report_url` | string | yes | |
| `seadex` | [`SeaDexRecord`](#shape-seadexrecord) | no | |
| `seq` | integer | yes | `0` to `9007199254740991` |
| `wire` | integer | yes | `-9007199254740991` to `9007199254740991` |

### Shape `EntryChecked`

An answer may carry members not listed here; a client ignores them.

Members of EntryChecked

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `copies` | array of [`CopyChecked`](#shape-copychecked) or null | yes | |

### Shape `EntryGrabs`

An answer may carry members not listed here; a client ignores them.

Members of EntryGrabs

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `al_id` | integer | yes | `1` to `2147483647` |
| `build` | string | yes | |
| `grabs` | array of [`CopyHistory`](#shape-copyhistory) or null | yes | |
| `seq` | integer | yes | `0` to `9007199254740991` |
| `wire` | integer | yes | `-9007199254740991` to `9007199254740991` |

### Shape `Envelope`

An answer may carry members not listed here; a client ignores them.

Members of Envelope

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `code` | string | yes | |
| `detail` | any JSON value | no | |
| `fields` | array of [`EnvelopeField`](#shape-envelopefield) | no | |
| `message` | string | yes | |
| `reason` | string | no | |
| `remediation` | string | yes | |
| `request_id` | string | yes | |
| `retry_after_ms` | integer | no | `0` to `9007199254740991` |
| `upstream` | [`Upstream`](#shape-upstream) | no | |

### Shape `EnvelopeField`

An answer may carry members not listed here; a client ignores them.

Members of EnvelopeField

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `code` | string | yes | |
| `message` | string | yes | |
| `path` | string | yes | |
| `range` | [`EnvelopeRange`](#shape-enveloperange) | no | |

### Shape `EnvelopeRange`

An answer may carry members not listed here; a client ignores them.

Members of EnvelopeRange

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `max` | integer | no | `-9007199254740991` to `9007199254740991` |
| `min` | integer | no | `-9007199254740991` to `9007199254740991` |
| `of` | [`RangeUnit`](#shape-rangeunit) | yes | |

### Shape `EpisodeRef`

An answer may carry members not listed here; a client ignores them.

Members of EpisodeRef

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `episode` | integer | yes | `-9007199254740991` to `9007199254740991` |
| `season` | integer | yes | `-9007199254740991` to `9007199254740991` |

### Shape `ExportFormat`

Type\: one of `"md"`, `"csv"`, `"json"`

### Shape `FactKind`

Type\: one of `"number"`, `"text"`, `"instant"`

### Shape `FactSpec`

An answer may carry members not listed here; a client ignores them.

Members of FactSpec

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `kind` | [`FactKind`](#shape-factkind) | yes | |
| `meaning` | string | yes | |
| `name` | string | yes | |
| `optional` | boolean | no | |
| `reading` | boolean | no | |
| `values` | array of string | no | |

### Shape `FactorRemovalRequest`

A member not listed here is refused.

Members of FactorRemovalRequest

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `assertion` | any JSON value | no | |
| `ceremony` | string | no | |
| `code` | string | no | |
| `end_other_sessions` | boolean | no | |

### Shape `Factors`

An answer may carry members not listed here; a client ignores them.

Members of Factors

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `owner_passwords_only` | boolean | yes | |
| `second_factor` | boolean | yes | |

### Shape `FactorsInput`

A member not listed here is refused.

Members of FactorsInput

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `owner_passwords_only` | boolean | yes | |
| `second_factor` | boolean | yes | |

### Shape `Facts`

Type\: map of string to any JSON value

### Shape `FailedTriesView`

An answer may carry members not listed here; a client ignores them.

Members of FailedTriesView

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `count` | integer | yes | `0` to `9007199254740991` |
| `locked` | boolean | yes | |
| `method` | string | yes | |

### Shape `Fault`

An answer may carry members not listed here; a client ignores them.

Members of Fault

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `code` | string | yes | |
| `path` | string | yes | |
| `range` | [`EnvelopeRange`](#shape-enveloperange) | no | |

### Shape `Feed`

An answer may carry members not listed here; a client ignores them.

Members of Feed

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `build` | string | yes | |
| `generation` | integer | yes | `0` to `9007199254740991` |
| `scopes` | array of [`FeedScope`](#shape-feedscope) or null | yes | |
| `seq` | integer | yes | `0` to `9007199254740991` |
| `wire` | integer | yes | `-9007199254740991` to `9007199254740991` |

### Shape `FeedKey`

An answer may carry members not listed here; a client ignores them.

Members of FeedKey

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `created_at` | string | yes | at most `35` characters; pattern `"^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\\.[0-9]{1,9})?(?:Z\|[+-][0-9]{2}:[0-9]{2})$"`; format `"date-time"` |
| `id` | integer | yes | `1` to `9007199254740991` |
| `last_used` | string | no | at most `35` characters; pattern `"^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\\.[0-9]{1,9})?(?:Z\|[+-][0-9]{2}:[0-9]{2})$"`; format `"date-time"` |
| `name` | string | yes | |
| `prefix` | string | yes | |
| `revoked_at` | string | no | at most `35` characters; pattern `"^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\\.[0-9]{1,9})?(?:Z\|[+-][0-9]{2}:[0-9]{2})$"`; format `"date-time"` |
| `suffix` | string | yes | |

### Shape `FeedKeyCreated`

An answer may carry members not listed here; a client ignores them.

Members of FeedKeyCreated

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `created_at` | string | yes | at most `35` characters; pattern `"^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\\.[0-9]{1,9})?(?:Z\|[+-][0-9]{2}:[0-9]{2})$"`; format `"date-time"` |
| `id` | integer | yes | `1` to `9007199254740991` |
| `key` | string | yes | |
| `last_used` | string | no | at most `35` characters; pattern `"^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\\.[0-9]{1,9})?(?:Z\|[+-][0-9]{2}:[0-9]{2})$"`; format `"date-time"` |
| `name` | string | yes | |
| `prefix` | string | yes | |
| `revoked_at` | string | no | at most `35` characters; pattern `"^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\\.[0-9]{1,9})?(?:Z\|[+-][0-9]{2}:[0-9]{2})$"`; format `"date-time"` |
| `suffix` | string | yes | |

### Shape `FeedKeyName`

A member not listed here is refused.

Members of FeedKeyName

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `name` | string | yes | |

### Shape `FeedKeys`

An answer may carry members not listed here; a client ignores them.

Members of FeedKeys

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `build` | string | yes | |
| `keys` | array of [`FeedKey`](#shape-feedkey) or null | yes | |
| `seq` | integer | yes | `0` to `9007199254740991` |
| `wire` | integer | yes | `-9007199254740991` to `9007199254740991` |

### Shape `FeedScope`

An answer may carry members not listed here; a client ignores them.

Members of FeedScope

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `configured` | boolean | yes | |
| `scope` | string | yes | |
| `served` | integer | yes | `0` to `9007199254740991` |

### Shape `FeedWithheld`

Type\: one of `"no_stated_run"`, `"series_not_in_sonarr"`, `"no_mapping"`, `"filtered"`, `"unobtainable"`

### Shape `File`

An answer may carry members not listed here; a client ignores them.

Members of File

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `bytes` | integer | yes | `0` to `9007199254740991` |
| `file` | string | yes | |
| `name` | string | yes | |

### Shape `Filters`

An answer may carry members not listed here; a client ignores them.

Members of Filters

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `animebytes` | boolean | yes | |
| `arr_tags_exclude` | array of string or null | yes | |
| `arr_tags_include` | array of string or null | yes | |
| `exclude_remux` | boolean | yes | |
| `exclude_specials` | boolean | yes | |
| `exclude_tags` | map of string to array of [`Surface`](#shape-surface) or null or null | yes | |
| `ignore` | array of integer or null | yes | |
| `require_dual_audio` | boolean | yes | |

### Shape `FiltersInput`

A member not listed here is refused.

Members of FiltersInput

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `animebytes` | boolean | yes | |
| `arr_tags_exclude` | array of string or null | yes | |
| `arr_tags_include` | array of string or null | yes | |
| `exclude_remux` | boolean | yes | |
| `exclude_specials` | boolean | yes | |
| `exclude_tags` | map of string to array of [`Surface`](#shape-surface) or null or null | yes | |
| `ignore` | array of integer or null | yes | |
| `require_dual_audio` | boolean | yes | |

### Shape `Finding`

An answer may carry members not listed here; a client ignores them.

Members of Finding

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `action` | [`Action`](#shape-action) | yes | |
| `al_id` | integer | yes | `1` to `2147483647` |
| `announced_at` | string | yes | at most `35` characters; pattern `"^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\\.[0-9]{1,9})?(?:Z\|[+-][0-9]{2}:[0-9]{2})$"`; format `"date-time"` |
| `arr` | [`Arr`](#shape-arr) | yes | |
| `arr_url` | string | no | |
| `build` | string | yes | |
| `finding` | string | yes | exactly `12` bytes |
| `held_groups` | array of string or null | yes | |
| `links` | array of [`FindingLink`](#shape-findinglink) or null | yes | |
| `order_name` | string | no | |
| `place_cause` | [`PlaceCause`](#shape-placecause) | no | |
| `recommended_group` | string | yes | |
| `resolved_at` | string | no | at most `35` characters; pattern `"^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\\.[0-9]{1,9})?(?:Z\|[+-][0-9]{2}:[0-9]{2})$"`; format `"date-time"` |
| `seadex_url` | string | yes | |
| `season` | integer | no | `-9007199254740991` to `9007199254740991` |
| `seq` | integer | yes | `0` to `9007199254740991` |
| `tags` | array of string or null | yes | |
| `title` | string | yes | |
| `wire` | integer | yes | `-9007199254740991` to `9007199254740991` |

### Shape `FindingLink`

An answer may carry members not listed here; a client ignores them.

Members of FindingLink

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `tracker` | string | yes | |
| `url` | string | yes | |

### Shape `Flag`

Type\: one of `"1"`, `"0"`

### Shape `Folder`

An answer may carry members not listed here; a client ignores them.

Members of Folder

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `folder` | string | yes | at most `255` bytes |
| `same_disk` | boolean | yes | |

### Shape `Folders`

An answer may carry members not listed here; a client ignores them.

Members of Folders

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `chosen` | string | no | at most `255` bytes |
| `folders` | array of [`Folder`](#shape-folder) or null | yes | |
| `gone` | boolean | yes | |

### Shape `GateCode`

Type\: one of `"held"`, `"slowed"`, `"unreachable"`, `"credential_wait"`, `"credential_disabled"`, `"paced"`

### Shape `GateDisable`

Type\: one of `"repeated"`

### Shape `GateHealth`

Type\: one of `"ok"`, `"degraded"`, `"disabled"`

### Shape `GatePool`

An answer may carry members not listed here; a client ignores them.

Members of GatePool

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `limit` | integer | yes | `0` to `9007199254740991` |
| `remaining` | integer | yes | `0` to `9007199254740991` |
| `reported` | boolean | yes | |
| `reset` | string | no | at most `35` characters; pattern `"^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\\.[0-9]{1,9})?(?:Z\|[+-][0-9]{2}:[0-9]{2})$"`; format `"date-time"` |

### Shape `GateState`

An answer may carry members not listed here; a client ignores them.

Members of GateState

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `code` | [`GateCode`](#shape-gatecode) | no | |
| `disable` | [`GateDisable`](#shape-gatedisable) | no | |
| `health` | [`GateHealth`](#shape-gatehealth) | yes | |
| `pool` | [`GatePool`](#shape-gatepool) | no | |
| `status` | integer | no | `-9007199254740991` to `9007199254740991` |
| `until` | string | no | at most `35` characters; pattern `"^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\\.[0-9]{1,9})?(?:Z\|[+-][0-9]{2}:[0-9]{2})$"`; format `"date-time"` |

### Shape `GeneralSettings`

An answer may carry members not listed here; a client ignores them.

Members of GeneralSettings

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `time_zone` | string | yes | at most `64` bytes |

### Shape `GeneralSettingsInput`

A member not listed here is refused.

Members of GeneralSettingsInput

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `time_zone` | string | yes | at most `64` bytes |

### Shape `GrabRecord`

An answer may carry members not listed here; a client ignores them.

Members of GrabRecord

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `al_id` | integer | no | `1` to `2147483647` |
| `arr` | [`Arr`](#shape-arr) | yes | |
| `at` | string | no | at most `35` characters; pattern `"^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\\.[0-9]{1,9})?(?:Z\|[+-][0-9]{2}:[0-9]{2})$"`; format `"date-time"` |
| `grabbed_at` | string | no | at most `35` characters; pattern `"^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\\.[0-9]{1,9})?(?:Z\|[+-][0-9]{2}:[0-9]{2})$"`; format `"date-time"` |
| `id` | string | yes | |
| `in_progress` | boolean | yes | |
| `indexer` | string | no | |
| `item` | integer | no | `-9007199254740991` to `9007199254740991` |
| `message` | string | no | |
| `progress` | integer | no | `-9007199254740991` to `9007199254740991` |
| `source` | [`GrabSource`](#shape-grabsource) | yes | |
| `state` | [`GrabState`](#shape-grabstate) | yes | |
| `step_message` | array of string | no | |
| `tier` | string | no | |
| `title` | string | yes | |

### Shape `GrabSource`

Type\: one of `"feed"`, `"arr"`

### Shape `GrabState`

Type\: one of `"grabbed"`, `"downloading"`, `"downloaded"`, `"import_blocked"`, `"download_failed"`, `"not_in_queue"`, `"imported"`, `"failed"`, `"ignored"`

### Shape `HarvestLatch`

Type\: one of `"malformed"`, `"rejected"`, `"no_progress"`

### Shape `HealthState`

Type\: one of `"ok"`, `"degraded"`, `"failing"`, `"unknown"`, `"not_configured"`

### Shape `HiddenReason`

Type\: one of `"specials_off"`, `"not_placed_in_series"`, `"other_copy_judged"`

### Shape `Holds`

An answer may carry members not listed here; a client ignores them.

Members of Holds

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `bytes` | integer | no | `0` to `9007199254740991` |
| `episodes` | integer | no | `0` to `9007199254740991` |
| `groups` | array of string or null | yes | |
| `newest_revision` | string | no | |
| `revision` | string | no | |
| `specials` | integer | no | `0` to `9007199254740991` |

### Shape `IgnoreSaved`

An answer may carry members not listed here; a client ignores them.

Members of IgnoreSaved

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `changed` | integer | yes | `0` to `9007199254740991` |

### Shape `Imported`

An answer may carry members not listed here; a client ignores them.

Members of Imported

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `absent` | array of string or null | yes | |
| `changed` | map of string to array of string or null or null | yes | |
| `kept` | array of string or null | yes | |
| `secrets_missing` | array of string or null | yes | |
| `sections` | array of string or null | yes | |
| `unknown` | map of string to integer or null | yes | |

### Shape `Indexer`

An answer may carry members not listed here; a client ignores them.

Members of Indexer

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `ab_torznab_url` | string | yes | |
| `nyaa_torznab_url` | string | yes | |

### Shape `IndexerCheck`

An answer may carry members not listed here; a client ignores them.

Members of IndexerCheck

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `checks` | array of [`TrackerCheck`](#shape-trackercheck) or null | yes | |

### Shape `IndexerInput`

A member not listed here is refused.

Members of IndexerInput

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `ab_torznab_url` | string | yes | |
| `nyaa_torznab_url` | string | yes | |

### Shape `IndexerSecrets`

A member not listed here is refused.

Members of IndexerSecrets

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `ab_passkey` | string | no | at most `4096` bytes; a secret, sent and never answered; format `"password"` |
| `prowlarr_key` | string | no | at most `4096` bytes; a secret, sent and never answered; format `"password"` |

### Shape `KeyCreatedResponse`

An answer may carry members not listed here; a client ignores them.

Members of KeyCreatedResponse

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `details` | [`KeyView`](#shape-keyview) | yes | |
| `key` | string | yes | |

### Shape `KeyRightsRequest`

A member not listed here is refused.

Members of KeyRightsRequest

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `rights` | array of string or null | yes | |

### Shape `KeyVerdict`

Type\: one of `"accepted"`, `"credential_wait"`, `"credential_disabled"`

### Shape `KeyView`

An answer may carry members not listed here; a client ignores them.

Members of KeyView

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `created_at` | string | yes | at most `35` characters; pattern `"^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\\.[0-9]{1,9})?(?:Z\|[+-][0-9]{2}:[0-9]{2})$"`; format `"date-time"` |
| `expires_at` | string | no | at most `35` characters; pattern `"^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\\.[0-9]{1,9})?(?:Z\|[+-][0-9]{2}:[0-9]{2})$"`; format `"date-time"` |
| `id` | integer | yes | `1` to `9007199254740991` |
| `label` | string | yes | |
| `last_used_at` | string | no | at most `35` characters; pattern `"^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\\.[0-9]{1,9})?(?:Z\|[+-][0-9]{2}:[0-9]{2})$"`; format `"date-time"` |
| `lineage_ids` | array of integer or null | yes | |
| `parent_key_id` | integer | no | `1` to `9007199254740991` |
| `paused` | boolean | yes | |
| `paused_above` | boolean | yes | |
| `prefix` | string | yes | |
| `previous_until` | string | no | at most `35` characters; pattern `"^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\\.[0-9]{1,9})?(?:Z\|[+-][0-9]{2}:[0-9]{2})$"`; format `"date-time"` |
| `rights` | array of [`RightView`](#shape-rightview) or null | yes | |
| `suffix` | string | yes | |
| `user_id` | integer | yes | `1` to `9007199254740991` |
| `username` | string | no | |

### Shape `LastChange`

Type\: one of `"added"`, `"found"`, `"resolved"`, `"cleared"`, `"verdict"`, `"hidden"`, `"kept"`

### Shape `LastSeen`

An answer may carry members not listed here; a client ignores them.

Members of LastSeen

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `at` | string | no | at most `35` characters; pattern `"^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\\.[0-9]{1,9})?(?:Z\|[+-][0-9]{2}:[0-9]{2})$"`; format `"date-time"` |
| `seq` | integer | yes | `0` to `9007199254740991` |

### Shape `LastSeenSet`

A member not listed here is refused.

Members of LastSeenSet

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `seq` | integer | yes | `0` to `9007199254740991` |

### Shape `LastSeenUndo`

A member not listed here is refused.

Members of LastSeenUndo

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `undo_of` | integer | yes | `0` to `9007199254740991` |

### Shape `Level`

Type\: one of `"problem"`, `"warning"`

### Shape `Library`

An answer may carry members not listed here; a client ignores them.

Members of Library

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `build` | string | yes | |
| `items` | array of [`LibraryCopy`](#shape-librarycopy) or null | yes | |
| `next_cursor` | string | no | |
| `offset` | integer | yes | `0` to `999999999999999` |
| `prev_cursor` | string | no | |
| `seq` | integer | yes | `0` to `9007199254740991` |
| `total` | integer | yes | `0` to `999999999999999` |
| `wire` | integer | yes | `-9007199254740991` to `9007199254740991` |

### Shape `LibraryCopy`

An answer may carry members not listed here; a client ignores them.

Members of LibraryCopy

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `action` | [`Action`](#shape-action) | no | |
| `action_reason` | string | no | |
| `al_id` | integer | yes | `1` to `2147483647` |
| `alt_titles` | array of string or null | yes | |
| `approx` | boolean | yes | |
| `arr` | [`Arr`](#shape-arr) | yes | |
| `baseline` | boolean | yes | |
| `by_size` | boolean | yes | |
| `dismissal` | [`CopyDismissal`](#shape-copydismissal) | no | |
| `filter` | string | no | |
| `grab` | [`GrabRecord`](#shape-grabrecord) | no | |
| `hidden_animebytes` | integer | no | `0` to `9007199254740991` |
| `hidden_reason` | [`HiddenReason`](#shape-hiddenreason) | no | |
| `holds` | [`Holds`](#shape-holds) | yes | |
| `id` | string | yes | |
| `item` | integer | yes | `-9007199254740991` to `9007199254740991` |
| `kept_from` | string | no | at most `35` characters; pattern `"^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\\.[0-9]{1,9})?(?:Z\|[+-][0-9]{2}:[0-9]{2})$"`; format `"date-time"` |
| `kept_reason` | string | no | |
| `last_change` | [`LastChange`](#shape-lastchange) | yes | |
| `matched_by` | [`MatchedBy`](#shape-matchedby) | no | |
| `monitored` | boolean | no | |
| `new` | boolean | yes | |
| `numbering` | [`Numbering`](#shape-numbering) | no | |
| `order_name` | string | no | |
| `place_cause` | [`PlaceCause`](#shape-placecause) | no | |
| `release_key` | string | no | |
| `releases` | array of [`CopyRelease`](#shape-copyrelease) or null | yes | |
| `scope` | [`CopyScope`](#shape-copyscope) | yes | |
| `seadex` | array of [`SeaDexRelease`](#shape-seadexrelease) or null | yes | |
| `series_anilist_ids` | array of integer | no | |
| `shape` | [`CopyShape`](#shape-copyshape) | yes | |
| `stale_inputs` | string | no | at most `35` characters; pattern `"^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\\.[0-9]{1,9})?(?:Z\|[+-][0-9]{2}:[0-9]{2})$"`; format `"date-time"` |
| `state_seq` | integer | yes | `0` to `9007199254740991` |
| `state_since` | string | yes | at most `35` characters; pattern `"^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\\.[0-9]{1,9})?(?:Z\|[+-][0-9]{2}:[0-9]{2})$"`; format `"date-time"` |
| `tier` | string | no | |
| `title` | string | yes | |
| `upgrade` | [`CopyUpgrade`](#shape-copyupgrade) | no | |
| `verdict` | [`Verdict`](#shape-verdict) | no | |
| `version` | integer | yes | `0` to `9007199254740991` |
| `withheld` | string | no | |
| `year` | integer | no | `-9007199254740991` to `9007199254740991` |

### Shape `LibraryCounts`

An answer may carry members not listed here; a client ignores them.

Members of LibraryCounts

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `build` | string | yes | |
| `facets` | [`LibraryFacets`](#shape-libraryfacets) | yes | |
| `matched` | integer | yes | `0` to `9007199254740991` |
| `seq` | integer | yes | `0` to `9007199254740991` |
| `total` | integer | yes | `0` to `9007199254740991` |
| `wire` | integer | yes | `-9007199254740991` to `9007199254740991` |

### Shape `LibraryFacets`

An answer may carry members not listed here; a client ignores them.

Members of LibraryFacets

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `action` | map of string to integer or null | yes | |
| `arr` | map of string to integer or null | yes | |
| `dismissed` | map of string to integer or null | yes | |
| `hidden` | map of string to integer or null | yes | |
| `ignored` | map of string to integer or null | yes | |
| `monitored` | map of string to integer or null | yes | |
| `need` | map of string to integer or null | yes | |
| `seen` | map of string to integer or null | yes | |
| `special` | map of string to integer or null | yes | |
| `verdict` | map of string to integer or null | yes | |

### Shape `LibraryFilter`

Type\: one of `"in"`, `"out"`, `"unmonitored"`

### Shape `LibrarySort`

Type\: one of `"title"`, `"-title"`, `"arr"`, `"-arr"`, `"verdict"`, `"-verdict"`, `"action"`, `"-action"`, `"size"`, `"-size"`, `"change"`, `"-change"`, `"special"`, `"-special"`

### Shape `List_Change`

An answer may carry members not listed here; a client ignores them.

Members of List\_Change

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `items` | array of [`Change`](#shape-change) or null | yes | |
| `next_cursor` | string | no | |
| `offset` | integer | yes | `0` to `999999999999999` |
| `prev_cursor` | string | no | |
| `total` | integer | yes | `0` to `999999999999999` |

### Shape `ListsWord`

An answer may carry members not listed here; a client ignores them.

Members of ListsWord

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `at` | map of string to string or null | yes | |

### Shape `Log`

An answer may carry members not listed here; a client ignores them.

Members of Log

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `level` | [`LogLevel`](#shape-loglevel) | yes | |

### Shape `LogActorView`

An answer may carry members not listed here; a client ignores them.

Members of LogActorView

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `key_id` | integer | no | `1` to `9007199254740991` |
| `key_suffix` | string | no | |
| `label` | string | no | |
| `out_of_band` | string | no | |
| `session_id` | string | no | |
| `user_agent` | string | no | |
| `user_id` | integer | no | `1` to `9007199254740991` |
| `username` | string | no | |

### Shape `LogClassView`

An answer may carry members not listed here; a client ignores them.

Members of LogClassView

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `class` | string | yes | |
| `count` | integer | yes | `0` to `9007199254740991` |
| `evicted` | integer | yes | `0` to `9007199254740991` |

### Shape `LogEntryView`

An answer may carry members not listed here; a client ignores them.

Members of LogEntryView

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `actor` | [`LogActorView`](#shape-logactorview) | yes | |
| `added` | array of string | no | |
| `at` | string | yes | at most `35` characters; pattern `"^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\\.[0-9]{1,9})?(?:Z\|[+-][0-9]{2}:[0-9]{2})$"`; format `"date-time"` |
| `browser_id` | string | no | |
| `class` | string | yes | |
| `detail` | string | no | |
| `former_name` | string | no | |
| `ip` | string | no | |
| `key_id` | integer | no | `1` to `9007199254740991` |
| `kind` | string | yes | |
| `method` | string | no | |
| `new_browser` | boolean | no | |
| `occurred_at` | string | yes | at most `35` characters; pattern `"^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\\.[0-9]{1,9})?(?:Z\|[+-][0-9]{2}:[0-9]{2})$"`; format `"date-time"` |
| `passkey_id` | integer | no | `1` to `9007199254740991` |
| `previous_sso_mode` | string | no | at most `32` bytes |
| `removed` | array of string | no | |
| `seq` | integer | yes | `1` to `9007199254740991` |
| `session_ids` | array of string | no | |
| `sso_mode` | string | no | at most `32` bytes |
| `user_id` | integer | no | `1` to `9007199254740991` |
| `username` | string | no | |

### Shape `LogInput`

A member not listed here is refused.

Members of LogInput

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `level` | [`LogLevel`](#shape-loglevel) | yes | |

### Shape `LogLevel`

Type\: one of `"debug"`, `"info"`, `"warn"`, `"error"`

### Shape `LogOrder`

Type\: one of `"-seq"`, `"seq"`

### Shape `LoginRequest`

A member not listed here is refused.

Members of LoginRequest

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `password` | string | yes | |
| `username` | string | yes | |

### Shape `Mapping`

An answer may carry members not listed here; a client ignores them.

Members of Mapping

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `anidb_id` | integer | no | `-9007199254740991` to `9007199254740991` |
| `season_kind` | string | no | |
| `season_tvdb` | integer | no | `-9007199254740991` to `9007199254740991` |
| `tmdb_movies` | array of integer | no | |
| `tvdb_id` | integer | no | `-9007199254740991` to `9007199254740991` |

### Shape `MatchedBy`

Type\: one of `"mapping"`, `"title"`

### Shape `MeResponse`

An answer may carry members not listed here; a client ignores them.

Members of MeResponse

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `can_link_oidc` | boolean | yes | |
| `methods` | [`MethodsView`](#shape-methodsview) | yes | |
| `owner` | boolean | yes | |
| `session` | [`CurrentSessionView`](#shape-currentsessionview) | yes | |
| `single_user` | boolean | yes | |
| `sso_only` | boolean | yes | |
| `user` | [`AccountView`](#shape-accountview) | yes | |

### Shape `MethodsView`

An answer may carry members not listed here; a client ignores them.

Members of MethodsView

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `locks` | array of string or null | yes | |
| `oidc_available` | boolean | yes | |
| `oidc_linked` | boolean | yes | |
| `passkey_count` | integer | yes | `0` to `9007199254740991` |
| `passkeys_available` | boolean | yes | |
| `password` | boolean | yes | |
| `recovery_code` | boolean | yes | |
| `second_factor_held` | boolean | yes | |
| `step_up` | array of string or null | yes | |
| `step_up_with_code` | boolean | yes | |
| `totp` | [`TOTPView`](#shape-totpview) | yes | |

### Shape `Move`

A member not listed here is refused.

Members of Move

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `folder` | string | yes | at most `255` bytes |

### Shape `NameRequest`

A member not listed here is refused.

Members of NameRequest

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `name` | string | yes | |

### Shape `NeedFilter`

Type\: one of `"any"`, `"upgrade"`, `"manual"`, `"maybe"`, `"withheld"`

### Shape `NewKeyRequest`

A member not listed here is refused.

Members of NewKeyRequest

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `expires_in_days` | integer | no | `0` to `9007199254740991` |
| `label` | string | yes | |
| `rights` | array of string or null | yes | |

### Shape `NoSecrets`

A member not listed here is refused.

### Shape `Notice`

An answer may carry members not listed here; a client ignores them.

Members of Notice

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `at` | string | no | at most `35` characters; pattern `"^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\\.[0-9]{1,9})?(?:Z\|[+-][0-9]{2}:[0-9]{2})$"`; format `"date-time"` |
| `backup_at` | string | no | at most `35` characters; pattern `"^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\\.[0-9]{1,9})?(?:Z\|[+-][0-9]{2}:[0-9]{2})$"`; format `"date-time"` |
| `feed_keys_off` | boolean | no | |
| `kind` | [`NoticeKind`](#shape-noticekind) | yes | |

### Shape `NoticeKind`

Type\: one of `"store_restored"`

### Shape `Numbering`

Type\: one of `"same"`, `"differs"`

### Shape `Only`

Type\: one of `"1"`

### Shape `OpenCheck`

Type\: one of `"same"`, `"updated"`, `"gone"`, `"error"`

### Shape `Override`

An answer may carry members not listed here; a client ignores them.

Members of Override

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `mapping` | [`Mapping`](#shape-mapping) | yes | |
| `saved_at` | string | yes | at most `35` characters; pattern `"^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\\.[0-9]{1,9})?(?:Z\|[+-][0-9]{2}:[0-9]{2})$"`; format `"date-time"` |
| `version` | integer | yes | `0` to `9007199254740991` |

### Shape `OverrideBody`

A member not listed here is refused.

Members of OverrideBody

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `record` | any JSON value | yes | |

### Shape `OverridePreview`

An answer may carry members not listed here; a client ignores them.

Members of OverridePreview

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `copies` | array of [`CopyPreview`](#shape-copypreview) or null | yes | |
| `tag` | string | yes | |
| `unmapped` | array of integer | no | |

### Shape `OverrideRow`

An answer may carry members not listed here; a client ignores them.

Members of OverrideRow

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `al_id` | integer | yes | `1` to `2147483647` |
| `override` | [`Override`](#shape-override) | yes | |
| `tag` | string | yes | |

### Shape `OverrideSaved`

An answer may carry members not listed here; a client ignores them.

Members of OverrideSaved

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `changed` | integer | no | `0` to `9007199254740991` |
| `saved_at` | string | yes | at most `35` characters; pattern `"^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\\.[0-9]{1,9})?(?:Z\|[+-][0-9]{2}:[0-9]{2})$"`; format `"date-time"` |
| `seq` | integer | no | `0` to `9007199254740991` |
| `tag` | string | yes | |
| `unmapped` | array of integer | no | |
| `version` | integer | yes | `0` to `9007199254740991` |

### Shape `Overrides`

An answer may carry members not listed here; a client ignores them.

Members of Overrides

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `build` | string | yes | |
| `overrides` | array of [`OverrideRow`](#shape-overriderow) or null | yes | |
| `seq` | integer | yes | `0` to `9007199254740991` |
| `wire` | integer | yes | `-9007199254740991` to `9007199254740991` |

### Shape `OverridesImport`

A member not listed here is refused.

Members of OverridesImport

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `dry_run` | boolean | yes | |
| `overrides` | any JSON value | yes | |
| `replace` | boolean | yes | |

### Shape `OverridesImported`

An answer may carry members not listed here; a client ignores them.

Members of OverridesImported

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `added` | integer | yes | `0` to `9007199254740991` |
| `changed` | integer | yes | `0` to `9007199254740991` |
| `removed` | integer | yes | `0` to `9007199254740991` |
| `seq` | integer | yes | `0` to `9007199254740991` |
| `unchanged` | integer | yes | `0` to `9007199254740991` |
| `unmapped` | array of integer | no | |
| `updated` | integer | yes | `0` to `9007199254740991` |

### Shape `PassCancelled`

An answer may carry members not listed here; a client ignores them.

Members of PassCancelled

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `pass_id` | integer | yes | `1` to `9007199254740991` |
| `state` | [`CancelState`](#shape-cancelstate) | yes | |

### Shape `PassKind`

Type\: one of `"reconcile"`, `"tick"`, `"reevaluate"`, `"entry"`

### Shape `PassPhase`

Type\: one of `"queued"`, `"started"`, `"probing"`, `"walking_sonarr"`, `"walking_radarr"`, `"checking_mapping"`, `"fetching_catalogue"`, `"fetching_window"`, `"fetching_entries"`, `"reading_items"`, `"building_feed"`, `"advancing_feed"`, `"matching"`, `"publishing"`

### Shape `PassStart`

A member not listed here is refused.

Members of PassStart

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `kind` | [`StartKind`](#shape-startkind) | yes | |

### Shape `PassStarted`

An answer may carry members not listed here; a client ignores them.

Members of PassStarted

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `pass_id` | integer | yes | `1` to `9007199254740991` |
| `position` | integer | yes | `0` to `9007199254740991` |

### Shape `PasskeyCapabilities`

An answer may carry members not listed here; a client ignores them.

Members of PasskeyCapabilities

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `pubKeyCredParams` | array of [`CredentialParameter`](#shape-credentialparameter) or null | yes | |

### Shape `PasskeyEndpointsResponse`

An answer may carry members not listed here; a client ignores them.

Members of PasskeyEndpointsResponse

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `capabilities` | [`PasskeyCapabilities`](#shape-passkeycapabilities) | no | |
| `enroll` | string | no | |
| `manage` | string | no | |

### Shape `PasskeyRegisteredResponse`

An answer may carry members not listed here; a client ignores them.

Members of PasskeyRegisteredResponse

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `passkey` | [`PasskeyView`](#shape-passkeyview) | yes | |
| `recovery_code` | string | no | |

### Shape `PasskeySignalAccepted`

An answer may carry members not listed here; a client ignores them.

Members of PasskeySignalAccepted

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `allAcceptedCredentialIds` | array of string or null | yes | |
| `rpId` | string | yes | |
| `userId` | string | yes | |

### Shape `PasskeySignalUser`

An answer may carry members not listed here; a client ignores them.

Members of PasskeySignalUser

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `displayName` | string | yes | |
| `name` | string | yes | |
| `rpId` | string | yes | |
| `userId` | string | yes | |

### Shape `PasskeySignals`

An answer may carry members not listed here; a client ignores them.

Members of PasskeySignals

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `allAcceptedCredentials` | [`PasskeySignalAccepted`](#shape-passkeysignalaccepted) | yes | |
| `currentUserDetails` | [`PasskeySignalUser`](#shape-passkeysignaluser) | yes | |

### Shape `PasskeySignedInResponse`

An answer may carry members not listed here; a client ignores them.

Members of PasskeySignedInResponse

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `clone_warning` | boolean | no | |
| `session_id` | string | yes | |
| `user` | [`AccountView`](#shape-accountview) | yes | |

### Shape `PasskeyStepOutcome`

An answer may carry members not listed here; a client ignores them.

Members of PasskeyStepOutcome

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `pending` | [`Pending`](#shape-pending) | no | |
| `signed_in` | [`PasskeySignedInResponse`](#shape-passkeysignedinresponse) | no | |

### Shape `PasskeyView`

An answer may carry members not listed here; a client ignores them.

Members of PasskeyView

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `attachment` | string | no | |
| `backed_up` | boolean | yes | |
| `backup_eligible` | boolean | yes | |
| `clone_warning` | boolean | no | |
| `created_at` | string | yes | at most `35` characters; pattern `"^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\\.[0-9]{1,9})?(?:Z\|[+-][0-9]{2}:[0-9]{2})$"`; format `"date-time"` |
| `id` | integer | yes | `1` to `9007199254740991` |
| `last_used_at` | string | no | at most `35` characters; pattern `"^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\\.[0-9]{1,9})?(?:Z\|[+-][0-9]{2}:[0-9]{2})$"`; format `"date-time"` |
| `name` | string | yes | |
| `removable` | boolean | yes | |
| `rp_id` | string | yes | |
| `transports` | array of string | no | |

### Shape `PasswordChangeRequest`

A member not listed here is refused.

Members of PasswordChangeRequest

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `current_password` | string | no | |
| `keep_keys` | boolean | no | |
| `password` | string | yes | |

### Shape `PasswordLengthView`

An answer may carry members not listed here; a client ignores them.

Members of PasswordLengthView

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `max` | integer | yes | `0` to `9007199254740991` |
| `min` | integer | yes | `0` to `9007199254740991` |

### Shape `PasswordRemoveRequest`

A member not listed here is refused.

Members of PasswordRemoveRequest

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `current_password` | string | yes | |

### Shape `PasswordRequest`

A member not listed here is refused.

Members of PasswordRequest

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `code` | string | no | |
| `password` | string | yes | |

### Shape `Past`

An answer may carry members not listed here; a client ignores them.

Members of Past

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `at` | string | yes | at most `35` characters; pattern `"^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\\.[0-9]{1,9})?(?:Z\|[+-][0-9]{2}:[0-9]{2})$"`; format `"date-time"` |
| `by` | [`Replacer`](#shape-replacer) | yes | |
| `files` | array of string or null | yes | |
| `refused` | [`Refused`](#shape-refused) | no | |
| `state` | string | yes | `1` to `255` bytes |
| `until` | string | yes | at most `35` characters; pattern `"^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\\.[0-9]{1,9})?(?:Z\|[+-][0-9]{2}:[0-9]{2})$"`; format `"date-time"` |

### Shape `Pending`

An answer may carry members not listed here; a client ignores them.

Members of Pending

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `methods` | array of string or null | yes | |
| `next` | string | yes | |
| `recovered` | boolean | no | |
| `ticket` | string | yes | |

### Shape `PendingTOTPBeginResponse`

An answer may carry members not listed here; a client ignores them.

Members of PendingTOTPBeginResponse

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `text` | string | yes | |
| `uri` | string | yes | |

### Shape `PhaseDuration`

An answer may carry members not listed here; a client ignores them.

Members of PhaseDuration

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `duration_ms` | integer | yes | `0` to `9007199254740991` |
| `phase` | [`PassPhase`](#shape-passphase) | yes | |

### Shape `PlaceCause`

Type\: one of `"not_placed"`, `"order_no_mapping_id"`, `"order_no_sonarr_id"`, `"order_not_in_order"`

### Shape `ProfileRequest`

A member not listed here is refused.

Members of ProfileRequest

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `display_name` | string | yes | |

### Shape `ProwlarrClass`

Type\: one of `"credentials"`, `"rate_limited"`, `"malformed"`, `"rejected"`, `"unavailable"`

### Shape `ProwlarrDetail`

An answer may carry members not listed here; a client ignores them.

Members of ProwlarrDetail

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `failures` | array of [`ProwlarrFailures`](#shape-prowlarrfailures) or null | yes | |
| `harvest_latch` | [`HarvestLatch`](#shape-harvestlatch) | no | |
| `last_at` | string | no | at most `35` characters; pattern `"^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\\.[0-9]{1,9})?(?:Z\|[+-][0-9]{2}:[0-9]{2})$"`; format `"date-time"` |
| `last_class` | [`ProwlarrClass`](#shape-prowlarrclass) | no | |
| `last_error` | string | no | |
| `latency_ms` | integer | yes | `0` to `9007199254740991` |
| `successes` | integer | yes | `0` to `9007199254740991` |

### Shape `ProwlarrFailures`

An answer may carry members not listed here; a client ignores them.

Members of ProwlarrFailures

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `class` | [`ProwlarrClass`](#shape-prowlarrclass) | yes | |
| `count` | integer | yes | `0` to `9007199254740991` |

### Shape `QueuedPass`

An answer may carry members not listed here; a client ignores them.

Members of QueuedPass

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `id` | integer | yes | `1` to `9007199254740991` |
| `kind` | [`PassKind`](#shape-passkind) | yes | |

### Shape `RangeUnit`

Type\: one of `"value"`, `"characters"`, `"bytes"`, `"items"`

### Shape `RecoveryCodeIssuedResponse`

An answer may carry members not listed here; a client ignores them.

Members of RecoveryCodeIssuedResponse

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `recovery_code` | string | no | |

### Shape `RecoveryCodeResponse`

An answer may carry members not listed here; a client ignores them.

Members of RecoveryCodeResponse

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `recovery_code` | string | yes | |

### Shape `Refused`

Type\: one of `"backup_newer"`, `"backup_older"`, `"backup_damaged"`, `"backup_other_app"`

### Shape `RegistrationResponseJSON`

A member not listed here is refused.

Members of RegistrationResponseJSON

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `authenticatorAttachment` | string | no | |
| `clientExtensionResults` | any JSON value | yes | |
| `id` | string | yes | |
| `rawId` | string | yes | |
| `response` | [`AuthenticatorAttestationResponseJSON`](#shape-authenticatorattestationresponsejson) | yes | |
| `type` | string | yes | |

### Shape `ReleaseCopy`

An answer may carry members not listed here; a client ignores them.

Members of ReleaseCopy

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `arr` | [`Arr`](#shape-arr) | yes | |
| `grab` | [`GrabRecord`](#shape-grabrecord) | no | |
| `id` | string | no | |
| `monitored` | boolean | no | |
| `title` | string | no | |

### Shape `ReleaseItem`

An answer may carry members not listed here; a client ignores them.

Members of ReleaseItem

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `al_id` | integer | no | `1` to `2147483647` |
| `bytes` | integer | no | `0` to `9007199254740991` |
| `copies` | array of [`ReleaseCopy`](#shape-releasecopy) or null | yes | |
| `first_seen` | string | yes | at most `35` characters; pattern `"^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\\.[0-9]{1,9})?(?:Z\|[+-][0-9]{2}:[0-9]{2})$"`; format `"date-time"` |
| `key` | string | yes | |
| `seadex` | string | no | |
| `title` | string | yes | |
| `tracker` | string | yes | |

### Shape `ReleaseNote`

Type\: one of `"broken"`, `"incomplete"`, `"url_error"`, `"unknown_tracker"`, `"unobtainable"`, `"filtered"`

### Shape `ReleaseStatus`

Type\: one of `"not_grabbed"`, `"grabbed"`, `"downloading"`, `"downloaded"`, `"import_blocked"`, `"download_failed"`, `"not_in_queue"`, `"imported"`, `"failed"`, `"ignored"`, `"unknown"`

### Shape `Releases`

An answer may carry members not listed here; a client ignores them.

Members of Releases

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `build` | string | yes | |
| `items` | array of [`ReleaseItem`](#shape-releaseitem) or null | yes | |
| `next_cursor` | string | no | |
| `offset` | integer | yes | `0` to `999999999999999` |
| `prev_cursor` | string | no | |
| `seq` | integer | yes | `0` to `9007199254740991` |
| `total` | integer | yes | `0` to `999999999999999` |
| `wire` | integer | yes | `-9007199254740991` to `9007199254740991` |

### Shape `Replaced`

An answer may carry members not listed here; a client ignores them.

Members of Replaced

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `states` | array of [`Past`](#shape-past) or null | yes | |
| `unread` | boolean | yes | |

### Shape `Replacer`

Type\: one of `"update"`, `"restore"`, `"back"`, `"reset"`

### Shape `Restore`

A member not listed here is refused.

Members of Restore

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `agreed` | array of string or null | no | |
| `files` | array of string | no | `1` to `100` items |
| `run` | string | yes | `1` to `255` bytes |
| `wish` | string | no | `16` to `64` bytes |

### Shape `RestoreItem`

A member not listed here is refused.

Members of RestoreItem

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `al_id` | integer | yes | `1` to `2147483647` |
| `arr` | [`Arr`](#shape-arr) | yes | |

### Shape `Right`

An answer may carry members not listed here; a client ignores them.

Members of Right

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `allows` | string | yes | |
| `label` | string | yes | |
| `name` | string | yes | |
| `warning` | boolean | no | |

### Shape `RightView`

An answer may carry members not listed here; a client ignores them.

Members of RightView

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `counts` | boolean | yes | |
| `name` | string | yes | |

### Shape `RunOutcome`

Type\: one of `"ok"`, `"degraded"`, `"failed"`, `"cancelled"`, `"skipped"`, `"interrupted"`

### Shape `RunRow`

An answer may carry members not listed here; a client ignores them.

Members of RunRow

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `baseline` | boolean | yes | |
| `changed` | integer | yes | `0` to `9007199254740991` |
| `class` | string | no | |
| `findings` | integer | yes | `0` to `9007199254740991` |
| `finished` | string | no | at most `35` characters; pattern `"^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\\.[0-9]{1,9})?(?:Z\|[+-][0-9]{2}:[0-9]{2})$"`; format `"date-time"` |
| `id` | integer | yes | `1` to `9007199254740991` |
| `judged` | integer | yes | `0` to `9007199254740991` |
| `kind` | [`PassKind`](#shape-passkind) | yes | |
| `new_items` | integer | yes | `0` to `9007199254740991` |
| `outcome` | [`RunOutcome`](#shape-runoutcome) | no | |
| `phase` | [`PassPhase`](#shape-passphase) | yes | |
| `phase_durations` | array of [`PhaseDuration`](#shape-phaseduration) | no | |
| `queued` | string | yes | at most `35` characters; pattern `"^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\\.[0-9]{1,9})?(?:Z\|[+-][0-9]{2}:[0-9]{2})$"`; format `"date-time"` |
| `reasons` | array of string | no | |
| `removed` | integer | yes | `0` to `9007199254740991` |
| `skipped` | array of [`SkippedArr`](#shape-skippedarr) | no | |
| `started` | string | no | at most `35` characters; pattern `"^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\\.[0-9]{1,9})?(?:Z\|[+-][0-9]{2}:[0-9]{2})$"`; format `"date-time"` |
| `step` | integer | no | `0` to `9007199254740991` |
| `steps` | integer | no | `0` to `9007199254740991` |
| `trigger` | string | yes | |

### Shape `RunningPass`

An answer may carry members not listed here; a client ignores them.

Members of RunningPass

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `id` | integer | yes | `1` to `9007199254740991` |
| `kind` | [`PassKind`](#shape-passkind) | yes | |
| `phase` | [`PassPhase`](#shape-passphase) | yes | |
| `started` | string | yes | at most `35` characters; pattern `"^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\\.[0-9]{1,9})?(?:Z\|[+-][0-9]{2}:[0-9]{2})$"`; format `"date-time"` |
| `step` | integer | no | `0` to `9007199254740991` |
| `steps` | integer | no | `0` to `9007199254740991` |

### Shape `Runs`

An answer may carry members not listed here; a client ignores them.

Members of Runs

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `others_can_change` | boolean | yes | |
| `others_can_read` | boolean | yes | |
| `runs` | array of [`BackupRun`](#shape-backuprun) or null | yes | |
| `same_disk` | boolean | yes | |

### Shape `Save_Address_NoSecrets`

A member not listed here is refused.

Members of Save\_Address\_NoSecrets

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `clear` | array of string or null | no | |
| `secrets` | [`NoSecrets`](#shape-nosecrets) | no | |
| `value` | [`AddressInput`](#shape-addressinput) | yes | |

### Shape `Save_ArrConnection_ArrSecrets`

A member not listed here is refused.

Members of Save\_ArrConnection\_ArrSecrets

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `clear` | array of string or null | no | |
| `secrets` | [`ArrSecrets`](#shape-arrsecrets) | no | |
| `value` | [`ArrConnectionInput`](#shape-arrconnectioninput) | yes | |

### Shape `Save_BackupSettings_NoSecrets`

A member not listed here is refused.

Members of Save\_BackupSettings\_NoSecrets

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `clear` | array of string or null | no | |
| `secrets` | [`NoSecrets`](#shape-nosecrets) | no | |
| `value` | [`BackupSettingsInput`](#shape-backupsettingsinput) | yes | |

### Shape `Save_Checks_NoSecrets`

A member not listed here is refused.

Members of Save\_Checks\_NoSecrets

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `clear` | array of string or null | no | |
| `secrets` | [`NoSecrets`](#shape-nosecrets) | no | |
| `value` | [`ChecksInput`](#shape-checksinput) | yes | |

### Shape `Save_Display_NoSecrets`

A member not listed here is refused.

Members of Save\_Display\_NoSecrets

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `clear` | array of string or null | no | |
| `secrets` | [`NoSecrets`](#shape-nosecrets) | no | |
| `value` | [`DisplayInput`](#shape-displayinput) | yes | |

### Shape `Save_Factors_NoSecrets`

A member not listed here is refused.

Members of Save\_Factors\_NoSecrets

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `clear` | array of string or null | no | |
| `secrets` | [`NoSecrets`](#shape-nosecrets) | no | |
| `value` | [`FactorsInput`](#shape-factorsinput) | yes | |

### Shape `Save_Filters_NoSecrets`

A member not listed here is refused.

Members of Save\_Filters\_NoSecrets

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `clear` | array of string or null | no | |
| `secrets` | [`NoSecrets`](#shape-nosecrets) | no | |
| `value` | [`FiltersInput`](#shape-filtersinput) | yes | |

### Shape `Save_GeneralSettings_NoSecrets`

A member not listed here is refused.

Members of Save\_GeneralSettings\_NoSecrets

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `clear` | array of string or null | no | |
| `secrets` | [`NoSecrets`](#shape-nosecrets) | no | |
| `value` | [`GeneralSettingsInput`](#shape-generalsettingsinput) | yes | |

### Shape `Save_Indexer_IndexerSecrets`

A member not listed here is refused.

Members of Save\_Indexer\_IndexerSecrets

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `clear` | array of string or null | no | |
| `secrets` | [`IndexerSecrets`](#shape-indexersecrets) | no | |
| `value` | [`IndexerInput`](#shape-indexerinput) | yes | |

### Shape `Save_Log_NoSecrets`

A member not listed here is refused.

Members of Save\_Log\_NoSecrets

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `clear` | array of string or null | no | |
| `secrets` | [`NoSecrets`](#shape-nosecrets) | no | |
| `value` | [`LogInput`](#shape-loginput) | yes | |

### Shape `Save_Stay_NoSecrets`

A member not listed here is refused.

Members of Save\_Stay\_NoSecrets

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `clear` | array of string or null | no | |
| `secrets` | [`NoSecrets`](#shape-nosecrets) | no | |
| `value` | [`StayInput`](#shape-stayinput) | yes | |

### Shape `Saved`

An answer may carry members not listed here; a client ignores them.

Members of Saved

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `at` | string | yes | at most `35` characters; pattern `"^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\\.[0-9]{1,9})?(?:Z\|[+-][0-9]{2}:[0-9]{2})$"`; format `"date-time"` |
| `by` | string | yes | |

### Shape `Scope`

Type\: one of `"season"`, `"episodes"`, `"series"`, `"movie"`, `"offered"`

### Shape `SeaDexFilter`

Type\: one of `"best"`, `"alt"`

### Shape `SeaDexRecord`

An answer may carry members not listed here; a client ignores them.

Members of SeaDexRecord

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `incomplete` | boolean | yes | |
| `notes` | string | yes | |
| `theoretical_best` | string | no | |
| `url` | string | yes | |

### Shape `SeaDexRelease`

An answer may carry members not listed here; a client ignores them.

Members of SeaDexRelease

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `best` | boolean | yes | |
| `bytes` | integer | no | `0` to `9007199254740991` |
| `current_bytes` | integer | no | `0` to `9007199254740991` |
| `group` | string | yes | |
| `notes` | array of [`ReleaseNote`](#shape-releasenote) | no | |
| `tracker` | string | yes | |
| `url` | string | no | |

### Shape `SecondFactorProof`

A member not listed here is refused.

Members of SecondFactorProof

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `assertion` | any JSON value | no | |
| `ceremony` | string | no | |
| `code` | string | no | |

### Shape `SecretState`

Type\: one of `"not_set"`, `"usable"`, `"again"`

### Shape `SectionEffect`

An answer may carry members not listed here; a client ignores them.

Members of SectionEffect

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `effect` | [`Effect`](#shape-effect) | yes | |
| `fields` | array of string or null | yes | |

### Shape `SectionLoss`

An answer may carry members not listed here; a client ignores them.

Members of SectionLoss

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `count` | integer | yes | `-2147483648` to `2147483647` |
| `field` | string | yes | |
| `oldest_at` | string | no | at most `35` characters; pattern `"^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\\.[0-9]{1,9})?(?:Z\|[+-][0-9]{2}:[0-9]{2})$"`; format `"date-time"` |

### Shape `SectionState`

An answer may carry members not listed here; a client ignores them.

Members of SectionState

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `deletes` | array of [`SectionLoss`](#shape-sectionloss) | no | |
| `effects` | array of [`SectionEffect`](#shape-sectioneffect) or null | yes | |
| `invalid` | boolean | yes | |
| `name` | string | yes | |
| `offered` | boolean | yes | |
| `saved` | [`Saved`](#shape-saved) | no | |
| `secret_missing` | boolean | yes | |
| `title` | string | yes | |

### Shape `Sections`

An answer may carry members not listed here; a client ignores them.

Members of Sections

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `confirmed` | boolean | no | |
| `missing` | array of array of string or null or null | yes | |
| `sections` | array of [`SectionState`](#shape-sectionstate) or null | yes | |
| `tag` | string | no | |
| `waits` | array of [`Effect`](#shape-effect) | no | |

### Shape `SecurityLogView`

An answer may carry members not listed here; a client ignores them.

Members of SecurityLogView

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `classes` | array of [`LogClassView`](#shape-logclassview) or null | yes | |
| `entries` | array of [`LogEntryView`](#shape-logentryview) or null | yes | |

### Shape `SeenFilter`

Type\: one of `"new"`, `"changed"`, `"resolved"`, `"verdict"`, `"cleared"`, `"added"`, `"hidden"`, `"kept"`

### Shape `SessionRenewedResponse`

An answer may carry members not listed here; a client ignores them.

Members of SessionRenewedResponse

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `next_ms` | integer | yes | `0` to `9007199254740991` |
| `renewed` | boolean | yes | |

### Shape `SessionView`

An answer may carry members not listed here; a client ignores them.

Members of SessionView

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `absolute_deadline` | string | no | at most `35` characters; pattern `"^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\\.[0-9]{1,9})?(?:Z\|[+-][0-9]{2}:[0-9]{2})$"`; format `"date-time"` |
| `auth_time` | string | no | at most `35` characters; pattern `"^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\\.[0-9]{1,9})?(?:Z\|[+-][0-9]{2}:[0-9]{2})$"`; format `"date-time"` |
| `browser_id` | string | no | |
| `created_at` | string | yes | at most `35` characters; pattern `"^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\\.[0-9]{1,9})?(?:Z\|[+-][0-9]{2}:[0-9]{2})$"`; format `"date-time"` |
| `current` | boolean | yes | |
| `id` | string | yes | |
| `idle_deadline` | string | yes | at most `35` characters; pattern `"^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\\.[0-9]{1,9})?(?:Z\|[+-][0-9]{2}:[0-9]{2})$"`; format `"date-time"` |
| `label` | string | no | |
| `last_activity` | string | yes | at most `35` characters; pattern `"^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\\.[0-9]{1,9})?(?:Z\|[+-][0-9]{2}:[0-9]{2})$"`; format `"date-time"` |
| `last_ip` | string | no | |
| `method` | string | yes | |
| `step_up_time` | string | no | at most `35` characters; pattern `"^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\\.[0-9]{1,9})?(?:Z\|[+-][0-9]{2}:[0-9]{2})$"`; format `"date-time"` |
| `trusted_device` | boolean | yes | |
| `user_agent` | string | no | |

### Shape `SetPasswordRequest`

A member not listed here is refused.

Members of SetPasswordRequest

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `password` | string | yes | |
| `ticket` | string | yes | |

### Shape `SettingsOf`

A member not listed here is refused.

Members of SettingsOf

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `agreed` | array of string or null | no | |
| `run` | string | yes | `1` to `255` bytes |

### Shape `SetupPasswordRequest`

A member not listed here is refused.

Members of SetupPasswordRequest

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `password` | string | yes | |
| `setup_choice` | any JSON value | no | |
| `token` | string | no | |
| `username` | string | yes | |

### Shape `SignInOutcome`

An answer may carry members not listed here; a client ignores them.

Members of SignInOutcome

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `credential_set` | [`CredentialSetResponse`](#shape-credentialsetresponse) | no | |
| `pending` | [`Pending`](#shape-pending) | no | |
| `signed_in` | [`SignedInResponse`](#shape-signedinresponse) | no | |

### Shape `SignedInResponse`

An answer may carry members not listed here; a client ignores them.

Members of SignedInResponse

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `session_id` | string | yes | |
| `user` | [`AccountView`](#shape-accountview) | yes | |

### Shape `SinceMark`

Type\: one of `"mark"`

### Shape `SkippedArr`

An answer may carry members not listed here; a client ignores them.

Members of SkippedArr

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `arr` | [`Arr`](#shape-arr) | yes | |
| `failure` | [`ArrFailure`](#shape-arrfailure) | no | |
| `reason` | string | yes | |

### Shape `StartKind`

Type\: one of `"tick"`, `"reconcile"`, `"reevaluate"`

### Shape `StateResponse`

An answer may carry members not listed here; a client ignores them.

Members of StateResponse

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `https_origin` | string | no | |
| `https_required` | array of string or null | yes | |
| `oidc_provider` | string | no | |
| `owner_passwords_only` | boolean | yes | |
| `passkey_login` | boolean | yes | |
| `passkeys` | boolean | yes | |
| `password_length` | [`PasswordLengthView`](#shape-passwordlengthview) | yes | |
| `registration` | string | yes | |
| `restored` | boolean | yes | |
| `secure` | boolean | yes | |
| `setup_required` | boolean | yes | |
| `setup_token_required` | boolean | yes | |
| `sso` | string | yes | at most `32` bytes |
| `totp` | boolean | yes | |

### Shape `Status`

An answer may carry members not listed here; a client ignores them.

Members of Status

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `build` | string | yes | |
| `components` | array of [`Component`](#shape-component) or null | yes | |
| `conditions` | array of [`CurrentCondition`](#shape-currentcondition) or null | yes | |
| `notices` | array of [`Notice`](#shape-notice) or null | yes | |
| `seq` | integer | yes | `0` to `9007199254740991` |
| `time_zone` | string | no | |
| `wire` | integer | yes | `-9007199254740991` to `9007199254740991` |
| `work` | [`Work`](#shape-work) | yes | |

### Shape `Stay`

An answer may carry members not listed here; a client ignores them.

Members of Stay

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `other_minutes` | integer | yes | `1` to `52560000` |
| `trusted_days` | integer | yes | `1` to `36500` |

### Shape `StayInput`

A member not listed here is refused.

Members of StayInput

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `other_minutes` | integer | yes | `1` to `52560000` |
| `trusted_days` | integer | yes | `1` to `36500` |

### Shape `StepUpCodeRequest`

A member not listed here is refused.

Members of StepUpCodeRequest

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `code` | string | yes | |

### Shape `StoreDetail`

An answer may carry members not listed here; a client ignores them.

Members of StoreDetail

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `conditions` | array of [`Condition`](#shape-condition) or null | yes | |

### Shape `StoreVerify`

An answer may carry members not listed here; a client ignores them.

Members of StoreVerify

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `faults` | array of string or null | yes | |

### Shape `Surface`

Type\: one of `"findings"`, `"report"`, `"feed"`

### Shape `TOTPBeginResponse`

An answer may carry members not listed here; a client ignores them.

Members of TOTPBeginResponse

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `text` | string | yes | |
| `ticket` | string | yes | |
| `uri` | string | yes | |

### Shape `TOTPFinishRequest`

A member not listed here is refused.

Members of TOTPFinishRequest

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `code` | string | yes | |
| `current_code` | string | no | |
| `ticket` | string | yes | |

### Shape `TOTPView`

An answer may carry members not listed here; a client ignores them.

Members of TOTPView

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `enrolled` | boolean | yes | |
| `removable` | boolean | yes | |
| `since` | string | no | at most `35` characters; pattern `"^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\\.[0-9]{1,9})?(?:Z\|[+-][0-9]{2}:[0-9]{2})$"`; format `"date-time"` |
| `usable` | boolean | yes | |

### Shape `Tag`

An answer may carry members not listed here; a client ignores them.

Members of Tag

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `count` | integer | yes | `0` to `9007199254740991` |
| `label` | string | yes | |
| `state` | [`TagState`](#shape-tagstate) | yes | |
| `tag` | string | yes | |

### Shape `TagState`

Type\: one of `"in_use"`, `"not_in_seadex"`

### Shape `Tags`

An answer may carry members not listed here; a client ignores them.

Members of Tags

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `build` | string | yes | |
| `seq` | integer | yes | `0` to `9007199254740991` |
| `tags` | array of [`Tag`](#shape-tag) or null | yes | |
| `wire` | integer | yes | `-9007199254740991` to `9007199254740991` |

### Shape `TicketRequest`

A member not listed here is refused.

Members of TicketRequest

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `ticket` | string | yes | |

### Shape `TrackerCheck`

An answer may carry members not listed here; a client ignores them.

Members of TrackerCheck

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `call` | [`CallFailure`](#shape-callfailure) | no | |
| `class` | [`ProwlarrClass`](#shape-prowlarrclass) | no | |
| `outcome` | [`ConnectionOutcome`](#shape-connectionoutcome) | yes | |
| `status` | integer | no | `-9007199254740991` to `9007199254740991` |
| `tracker` | [`TrackerFilter`](#shape-trackerfilter) | yes | |

### Shape `TrackerFilter`

Type\: one of `"nyaa"`, `"ab"`

### Shape `Trouble`

Type\: one of `"running"`, `"not_kept"`, `"folder_gone"`, `"no_room"`, `"damaged"`, `"refused"`, `"unknown"`, `"store_lost"`, `"failed"`

### Shape `UnreachableCause`

Type\: one of `"dns"`, `"refused"`, `"reset"`, `"tls"`, `"redirect"`, `"unknown"`

### Shape `UnreadSeries`

An answer may carry members not listed here; a client ignores them.

Members of UnreadSeries

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `arr_id` | integer | yes | `-9007199254740991` to `9007199254740991` |
| `failure` | [`ArrFailure`](#shape-arrfailure) | no | |

### Shape `Upstream`

An answer may carry members not listed here; a client ignores them.

Members of Upstream

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `service` | string | yes | |
| `status` | integer | no | `100` to `599` |

### Shape `Verdict`

Type\: one of `"have_best"`, `"have_alt"`, `"have_older_revision"`, `"have_unlisted"`, `"unverified"`, `"unattributed"`, `"withheld"`, `"no_file"`, `"not_on_seadex"`

### Shape `VersionAnswer`

An answer may carry members not listed here; a client ignores them.

Members of VersionAnswer

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `api` | string | yes | |
| `app` | string | no | |

### Shape `View_Address`

An answer may carry members not listed here; a client ignores them.

Members of View\_Address

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `invalid` | array of [`Fault`](#shape-fault) | no | |
| `offered` | [`Address`](#shape-address) | no | |
| `saved` | [`Saved`](#shape-saved) | no | |
| `secrets` | map of string to [`SecretState`](#shape-secretstate) or null | yes | |
| `tag` | string | yes | |
| `value` | [`Address`](#shape-address) | yes | |

### Shape `View_ArrConnection`

An answer may carry members not listed here; a client ignores them.

Members of View\_ArrConnection

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `invalid` | array of [`Fault`](#shape-fault) | no | |
| `offered` | [`ArrConnection`](#shape-arrconnection) | no | |
| `saved` | [`Saved`](#shape-saved) | no | |
| `secrets` | map of string to [`SecretState`](#shape-secretstate) or null | yes | |
| `tag` | string | yes | |
| `value` | [`ArrConnection`](#shape-arrconnection) | yes | |

### Shape `View_BackupSettings`

An answer may carry members not listed here; a client ignores them.

Members of View\_BackupSettings

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `invalid` | array of [`Fault`](#shape-fault) | no | |
| `offered` | [`BackupSettings`](#shape-backupsettings) | no | |
| `saved` | [`Saved`](#shape-saved) | no | |
| `secrets` | map of string to [`SecretState`](#shape-secretstate) or null | yes | |
| `tag` | string | yes | |
| `value` | [`BackupSettings`](#shape-backupsettings) | yes | |

### Shape `View_Checks`

An answer may carry members not listed here; a client ignores them.

Members of View\_Checks

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `invalid` | array of [`Fault`](#shape-fault) | no | |
| `offered` | [`Checks`](#shape-checks) | no | |
| `saved` | [`Saved`](#shape-saved) | no | |
| `secrets` | map of string to [`SecretState`](#shape-secretstate) or null | yes | |
| `tag` | string | yes | |
| `value` | [`Checks`](#shape-checks) | yes | |

### Shape `View_Display`

An answer may carry members not listed here; a client ignores them.

Members of View\_Display

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `invalid` | array of [`Fault`](#shape-fault) | no | |
| `offered` | [`Display`](#shape-display) | no | |
| `saved` | [`Saved`](#shape-saved) | no | |
| `secrets` | map of string to [`SecretState`](#shape-secretstate) or null | yes | |
| `tag` | string | yes | |
| `value` | [`Display`](#shape-display) | yes | |

### Shape `View_Factors`

An answer may carry members not listed here; a client ignores them.

Members of View\_Factors

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `invalid` | array of [`Fault`](#shape-fault) | no | |
| `offered` | [`Factors`](#shape-factors) | no | |
| `saved` | [`Saved`](#shape-saved) | no | |
| `secrets` | map of string to [`SecretState`](#shape-secretstate) or null | yes | |
| `tag` | string | yes | |
| `value` | [`Factors`](#shape-factors) | yes | |

### Shape `View_Filters`

An answer may carry members not listed here; a client ignores them.

Members of View\_Filters

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `invalid` | array of [`Fault`](#shape-fault) | no | |
| `offered` | [`Filters`](#shape-filters) | no | |
| `saved` | [`Saved`](#shape-saved) | no | |
| `secrets` | map of string to [`SecretState`](#shape-secretstate) or null | yes | |
| `tag` | string | yes | |
| `value` | [`Filters`](#shape-filters) | yes | |

### Shape `View_GeneralSettings`

An answer may carry members not listed here; a client ignores them.

Members of View\_GeneralSettings

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `invalid` | array of [`Fault`](#shape-fault) | no | |
| `offered` | [`GeneralSettings`](#shape-generalsettings) | no | |
| `saved` | [`Saved`](#shape-saved) | no | |
| `secrets` | map of string to [`SecretState`](#shape-secretstate) or null | yes | |
| `tag` | string | yes | |
| `value` | [`GeneralSettings`](#shape-generalsettings) | yes | |

### Shape `View_Indexer`

An answer may carry members not listed here; a client ignores them.

Members of View\_Indexer

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `invalid` | array of [`Fault`](#shape-fault) | no | |
| `offered` | [`Indexer`](#shape-indexer) | no | |
| `saved` | [`Saved`](#shape-saved) | no | |
| `secrets` | map of string to [`SecretState`](#shape-secretstate) or null | yes | |
| `tag` | string | yes | |
| `value` | [`Indexer`](#shape-indexer) | yes | |

### Shape `View_Log`

An answer may carry members not listed here; a client ignores them.

Members of View\_Log

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `invalid` | array of [`Fault`](#shape-fault) | no | |
| `offered` | [`Log`](#shape-log) | no | |
| `saved` | [`Saved`](#shape-saved) | no | |
| `secrets` | map of string to [`SecretState`](#shape-secretstate) or null | yes | |
| `tag` | string | yes | |
| `value` | [`Log`](#shape-log) | yes | |

### Shape `View_Stay`

An answer may carry members not listed here; a client ignores them.

Members of View\_Stay

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `invalid` | array of [`Fault`](#shape-fault) | no | |
| `offered` | [`Stay`](#shape-stay) | no | |
| `saved` | [`Saved`](#shape-saved) | no | |
| `secrets` | map of string to [`SecretState`](#shape-secretstate) or null | yes | |
| `tag` | string | yes | |
| `value` | [`Stay`](#shape-stay) | yes | |

### Shape `Why`

Type\: one of `"nightly"`, `"by_hand"`, `"by_key"`, `"unknown"`

### Shape `Withdraw`

A member not listed here is refused.

Members of Withdraw

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `asked` | string | yes | at most `35` characters; pattern `"^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\\.[0-9]{1,9})?(?:Z\|[+-][0-9]{2}:[0-9]{2})$"`; format `"date-time"` |

### Shape `Work`

An answer may carry members not listed here; a client ignores them.

Members of Work

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `next_full_check` | string | no | at most `35` characters; pattern `"^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\\.[0-9]{1,9})?(?:Z\|[+-][0-9]{2}:[0-9]{2})$"`; format `"date-time"` |
| `queued` | array of [`QueuedPass`](#shape-queuedpass) or null | yes | |
| `running` | [`RunningPass`](#shape-runningpass) | no | |

Generated by wiregen from the OpenAPI document of version `1.0`.
