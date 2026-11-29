// SPDX-License-Identifier: Apache-2.0

/** A fake browser client for tests that use the real Logto React provider. */
export class FakeLogtoClient {
  isSignInRedirected = async () => false;
  handleSignInCallback = async () => {};
  isAuthenticated = async () => true;
  getAccessToken = async () => "token";
  getIdTokenClaims = async () => ({ sub: "user-1" });
  getRefreshToken = async () => undefined;
  getAccessTokenClaims = async () => ({});
  getOrganizationToken = async () => undefined;
  getOrganizationTokenClaims = async () => ({});
  getIdToken = async () => undefined;
  signIn = async (_redirectUri: string) => {};
  signOut = async () => {};
  fetchUserInfo = async () => ({});
  clearAccessToken = async () => {};
  clearAllTokens = async () => {};
}
