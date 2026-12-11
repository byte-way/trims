/**
 * Password policy shared by sign-up, reset-password and the change-password form
 * in Settings -> Security. Keeping one list means a password accepted on one
 * screen is never refused on another.
 */
export type PasswordRule = { id: string; label: string; test: (pw: string) => boolean };

export const PASSWORD_RULES: PasswordRule[] = [
  { id: "len", label: "At least 8 characters", test: (p) => p.length >= 8 },
  { id: "case", label: "Upper & lowercase letters", test: (p) => /[a-z]/.test(p) && /[A-Z]/.test(p) },
  { id: "num", label: "At least one number", test: (p) => /\d/.test(p) },
  { id: "sym", label: "At least one symbol", test: (p) => /[^a-zA-Z0-9]/.test(p) },
];
/** One sentence naming the whole rule, for a form error. */
export const PASSWORD_RULE_MESSAGE =
  "Use at least 8 characters with upper and lowercase letters, a number and a symbol";

/** True when the password satisfies every rule. */
export function isStrongPassword(pw: string): boolean {
  return PASSWORD_RULES.every((r) => r.test(pw));
}

/** The server's upper bound. auth.ValidatePassword checks len(pw), which is bytes. */
const PASSWORD_MAX_LENGTH = 128;

/** Every rule, plus the server's length limit, so the form never accepts a password the server refuses. */
export function passwordMeetsRules(pw: string): boolean {
  return new TextEncoder().encode(pw).length <= PASSWORD_MAX_LENGTH && isStrongPassword(pw);
}
