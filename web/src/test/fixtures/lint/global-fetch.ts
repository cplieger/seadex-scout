export const load = (url: string): Promise<Response> => globalThis.fetch(url);
