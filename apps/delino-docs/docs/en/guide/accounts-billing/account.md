# Delino account

One Delino account identifies you in [Delino Console](https://console.delino.io) and [Delino Accounts](https://accounts.delino.io).

## Create an account

1. Open [Delino Console](https://console.delino.io) and select **Sign in with Delino**.
2. On the sign-in page, create an account. You can use a Google account, or enter a username, a password and an email address.
3. If you entered an email address, confirm it with the code that you receive.

You return to the console when the account is ready.

Your email address matters for billing. Invitations to a billing account work only for the primary email address of your account, and billing emails go to that address.

## Sign in

Sign in to [Delino Console](https://console.delino.io). Delino creates your personal organization automatically.

Use one of these methods:

- Your username or email address, with your password.
- Your email address, with a code that the sign-in page sends you.
- Google.
- A passkey that you added to your account.

The sign-in page can also ask you to set up a second factor: an authenticator app, a passkey or backup codes.

If you forgot your password, sign in with your email address and a code. You cannot reset a password on the sign-in page. After you sign in, you can set a new password on the **Security** page of [Delino Accounts](https://accounts.delino.io).

## Sign out

Select **Sign out** at the top of the page. In Delino Console on a phone or a narrow window, open the **Account and language** menu first. If the page says that the shared sign-out did not start, select **Retry sign-out**. Until it succeeds, your Delino session can still be active in the browser.

## Change the language

Delino Console and Delino Accounts each have a **Language** menu at the top of the page. In Delino Console on a phone or a narrow window, the menu is inside **Account and language** after you sign in. You can choose English, Korean, Japanese, Simplified Chinese, Spanish, French, German or Brazilian Portuguese.

- At first, Delino Console and Delino Accounts use your browser's language if it is available, and English otherwise.
- The browser stores your selection separately for Delino Console and for Delino Accounts. The selection does not carry over to another browser or device.
- In Delino Accounts, you can also save a language with your account on the **Preferences** page.
- The Polar checkout opens in the language that you use in Delino Accounts. Polar has no Simplified Chinese version, so with that language the checkout is in English.
- Emails about invitations and billing are always in English. Some error messages from the server are also in English.

Amounts and dates follow the selected language. Enter credit amounts in multiples of 10, for example `25000` or `25,000`.

## Manage your account {#manage-account}

Select **Manage account** on the home page of [Delino Accounts](https://accounts.delino.io). The **Account** group in the sidebar has these pages:

| Page                   | What you can do                                                                                     |
| ---------------------- | --------------------------------------------------------------------------------------------------- |
| **Profile**            | Change your display name, username and photo. Select **Change email** to change your email address. |
| **Security**           | Manage passkeys, your password, an authenticator app and recovery codes.                            |
| **Sessions**           | Sign out other devices and revoke the access of authorized applications.                            |
| **Connected accounts** | Connect or disconnect the providers that you can sign in with.                                      |
| **Preferences**        | Set your language, time zone, color theme and email notifications.                                  |
| **Danger zone**        | Export your account data or delete your account.                                                    |

Some of these tasks open the Delino sign-in settings, which can ask you to verify your identity again.

## Export your data or delete your account {#delete-account}

To export your data, open **Danger zone** and select **Request data export**. Delino emails your profile, preferences and billing account memberships as JSON to your primary email address. You can request up to three exports in 24 hours.

Before you delete your account, do these tasks:

- Transfer or delete each billing account that you own. See [Members and roles](/guide/accounts-billing/members#transfer).
- Transfer or delete each team organization that you own, in [Delino Console](https://console.delino.io) under **Settings** → **Members**.
- If SandRun, SandFlow and Gateway Cloud are linked for your personal organization, unlink them. In the billing account, open **Organizations**, enter the slug of your personal organization and select **Unlink services**. If you cannot manage that billing account, ask its owner or an admin to do this.

Then, in **Danger zone**, select **Delete account**, type `DELETE` and confirm.

**Warning:** Deletion cannot be undone. It removes your profile, preferences, passkeys, sessions and personal organization, and ends your membership in teams and shared billing accounts.

## Leave a billing account or manage a team

- **Leave a billing account:** See [Members and roles](/guide/accounts-billing/members#leave).
- **Delete a billing account:** See [Members and roles](/guide/accounts-billing/members#delete).
- **Manage team members:** In [Delino Console](https://console.delino.io), open **Settings** → **Members**. Only the owner can appoint admins or transfer ownership. An admin can remove ordinary members.

## Data in Delino Accounts

- Members of a billing account see your display name, your role and the date you joined. If your account has no display name, they see your user ID.
- You enter payment details only in the Polar checkout. Delino does not receive card numbers.
- Delino keeps usage records, the ledger, credit records and billing audit events for 7 years, even after you delete a billing account or an organization.

## Next steps

- [Set up billing](/guide/accounts-billing#set-up-billing).
- [Members and roles](/guide/accounts-billing/members) tells you how to accept an invitation.
