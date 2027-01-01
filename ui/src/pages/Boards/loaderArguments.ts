import type { LoaderFunctionArgs } from "react-router";

// For tests: what the router gives every loader of one navigation, or of one
// reload.
export const loaderArguments = (path = "/boards") =>
  ({
    request: new Request(`http://localhost${path}`),
    params: {},
  }) as unknown as LoaderFunctionArgs;
