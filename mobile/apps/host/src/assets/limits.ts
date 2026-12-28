/**
 * One authority for files crossing the PC/mobile asset bridge.
 * The realtime business protocol carries cards only; file bytes are encrypted
 * and transferred through object storage.
 */
export const ASSET_MAX_FILE_BYTES = 60 * 1024 * 1024;
export const ASSET_MAX_TURN_BYTES = 100 * 1024 * 1024;
