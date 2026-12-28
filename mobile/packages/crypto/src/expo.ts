/**
 * Expo / React Native Web Crypto 适配层
 *
 * 本包底层依赖 Web Crypto API（globalThis.crypto.subtle）。
 * - Node 20+：内置 globalThis.crypto.subtle ✓
 * - Cloudflare Worker：内置 globalThis.crypto.subtle ✓
 * - React Native：默认不提供，需安装 expo-crypto 或其他 polyfill
 *
 * 本模块不实际依赖 expo-crypto（保持包零依赖），
 * 仅提供检测与明确错误提示。
 */

/**
 * 检测当前环境是否有可用的 Web Crypto API（含 subtle）。
 *
 * @returns 是否可用
 */
export function isWebCryptoAvailable(): boolean {
  return (
    typeof globalThis !== 'undefined' &&
    typeof (globalThis as { crypto?: Crypto }).crypto !== 'undefined' &&
    typeof (globalThis as { crypto?: Crypto }).crypto?.subtle !== 'undefined'
  );
}

/**
 * 确保当前环境有可用的 Web Crypto API。
 * 如果不可用，抛出明确错误提示安装 expo-crypto 或 polyfill。
 *
 * 在 React Native 入口处调用：
 * ```typescript
 * import { ensureCrypto } from '@codex-mobile/crypto/expo';
 * ensureCrypto();
 * ```
 *
 * @throws 如果 globalThis.crypto.subtle 不可用
 */
export function ensureCrypto(): void {
  if (!isWebCryptoAvailable()) {
    throw new Error(
      '[@codex-mobile/crypto] Web Crypto API (globalThis.crypto.subtle) is not available. ' +
        'For React Native / Expo, install "expo-crypto" (>=12) and polyfill globalThis.crypto ' +
        'before importing @codex-mobile/crypto. ' +
        'See: https://docs.expo.dev/versions/latest/sdk/crypto/ ' +
        '本包不得降级为明文——必须提供 WebCrypto polyfill。',
    );
  }
}

/**
 * 检测当前是否运行在 React Native 环境。
 *
 * @returns 是否为 React Native
 */
export function isReactNative(): boolean {
  return (
    typeof navigator !== 'undefined' &&
    navigator.product === 'ReactNative'
  );
}

/**
 * 在 React Native 环境下自动检测 WebCrypto 可用性。
 * 如果检测到 RN 但 WebCrypto 不可用，打印警告。
 *
 * 此函数在模块加载时自动调用，也可手动调用。
 */
export function autoDetectAndWarn(): void {
  if (isReactNative() && !isWebCryptoAvailable()) {
    console.warn(
      '[@codex-mobile/crypto] React Native 环境检测到，但 Web Crypto API 不可用。' +
        '请安装 expo-crypto 并在应用入口 polyfill globalThis.crypto。',
    );
  }
}

// 模块加载时自动检测
autoDetectAndWarn();
