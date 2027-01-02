// fetch rejects with a TypeError when a request never got an answer; each
// browser words it differently. Giving up on one (requestSessionCookies) is a
// TimeoutError.
export const isUnreachable = (error: unknown) =>
  (error instanceof TypeError &&
    /fetch|network|load failed/i.test(error.message)) ||
  (error instanceof DOMException && error.name === "TimeoutError");
