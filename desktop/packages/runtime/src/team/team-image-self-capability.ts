import type { TeamDynamicTool } from "./team-owned-provider";
import { teamImageSelfVerificationAvailable } from "./team-native-image-self";

const selfDescriptor = Object.freeze({ schema: "team-image-self-verification/v1", admission: "team-image-self-admission/v1",
  read_only: true, max_spec_bytes: 64 * 1024, max_result_bytes: 256 * 1024 } as const);

/** Describes only the connected self implementation and an actually available
 * fixed Worker. The public team execution gate remains independently required. */
export function teamImageSelfCapabilitiesForWorker(workerExecutable: string | undefined, tools: readonly TeamDynamicTool[]): {
  image_self_verification?: typeof selfDescriptor;
} {
  return tools.some(tool => tool.logicalName === "verify_image_assets") && teamImageSelfVerificationAvailable(workerExecutable)
    ? { image_self_verification: selfDescriptor } : {};
}
