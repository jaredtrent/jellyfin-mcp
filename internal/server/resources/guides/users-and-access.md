# Users and Access Control

Create accounts, restrict each one to its own libraries, and set parental controls for children's accounts.

Every person who uses the server gets their own account, which keeps watch history, favorites, and resume positions separate. An account's policy decides what it can see and do. `jellyfin_users action=create` creates an account, and `action=update_policy` changes its policy.

## Roles

- **Administrator**: Reaches the dashboard, every setting, every user, and every library.
- **User**: Plays media from the libraries the policy grants.
- **Disabled**: The account exists, but it can't sign in.

The dashboard groups a user's settings into four tabs: Profile, Library Access, Parental Control, and Password.

## Library Access

Restrict an account to specific libraries by name or ID (which automatically turns off `enable_all_folders`):

~~~
jellyfin_users action=update_policy user_id=<username-or-id>
  enabled_folder_ids=["<library-name-or-id>", "<library-name-or-id>"]
~~~

`jellyfin_libraries` lists your library names and IDs. An account without access to all libraries doesn't receive a library you add later, so grant it when you create the library. On the same tab in the dashboard, turning off access from all devices makes an administrator approve each new device the account signs in from.

## Parental Controls

Set parental controls with `jellyfin_users action=update_policy` by merging fields into `policy` (or configure them on the account's Parental Control tab in Dashboard > Users):

~~~
jellyfin_users action=update_policy user_id=<username-or-id>
  policy={
    "MaxParentalRating": 5,
    "BlockUnratedItems": ["Movie", "Series"],
    "BlockedTags": ["horror"],
    "AllowedTags": [],
    "AccessSchedules": [{"DayOfWeek": "Everyday", "StartHour": 7, "EndHour": 20}]
  }
~~~

- **MaxParentalRating**: Numeric rating threshold above which items stay hidden (`null` removes the limit). In US ratings, `1` corresponds to G and TV-Y, `2` to TV-Y7, `3` to TV-G, `5` to PG and TV-PG, `7` to PG-13, and `8` to TV-14.
- **BlockUnratedItems**: Item types without a recognized rating that stay hidden instead of passing the rating limit, such as `["Movie", "Series"]`.
- **BlockedTags**: Hides any item carrying one of the listed tags. Add tags such as `violence` to items with `jellyfin_metadata`, then list them here.
- **AllowedTags**: Restricts visibility to items carrying at least one listed tag when non-empty.
- **AccessSchedules**: Limits sign-in to the listed days (`"Everyday"`, `"Weekday"`, `"Weekend"`, or `"Monday"` through `"Sunday"`) and hours (`0`–`24`). Playback stops when the window closes.

## Failed Logins

Jellyfin locks an account after repeated failed logins: three attempts for a user and five for an administrator, unless the policy sets its own threshold, and a threshold of -1 turns the lock off. An administrator unlocks the account by clearing Disable this user under Additional options and saving. When the locked account is the only administrator, see jellyfin://guides/troubleshooting for the database fix.

## Invitations

jfa-go is a third-party account manager that hands out invitation links, so people create their own accounts with a policy you chose in advance instead of asking you for a password.

## Sources

- https://jellyfin.org/docs/general/server/users/adding-managing-users/
