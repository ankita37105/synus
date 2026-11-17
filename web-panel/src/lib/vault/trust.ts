// Trust step for a server's vault daemon (PVAULT-NODE 6.1).
// Strong path: the install command carries `--vault-fp <fp of the vault signing key>` so the node only ever accepts
// a roster signed by this key. Fallback: the user clicks "Trust this server's vault" and the browser signs
// "pv1|trust|node_id|fp|ts" with the signing key.
import { vaultFingerprint } from './crypto';
import { b64e, b64d, utf8 } from './encoding';
import { hasRing, getRing } from './session';
import { sodiumNow } from './sodium';

/** Fingerprint of the user's vault signing key, or '' when there is no unlocked vault in this browser. */
export async function signKeyFingerprint(): Promise<string> {
	if (!hasRing()) return '';
	try {
		return await vaultFingerprint(b64e(getRing().keys.signPub));
	} catch {
		return '';
	}
}

/** Append `--vault-fp` to an install/repair command (a no-op without a fingerprint or when already present). */
export function withVaultFp(command: string, fp: string): string {
	if (!command || !fp || command.includes('--vault-fp')) return command;
	return `${command} --vault-fp ${fp}`;
}

export const trustMessage = (nodeId: string, nodeVaultFp: string, ts: number) => `pv1|trust|${nodeId}|${nodeVaultFp}|${ts}`;

/** Signature confirming that this server's vault may use the user's signing key. `nodeVaultFp` is the node's vault fingerprint the user pinned. */
export function signTrust(signSecret: Uint8Array, nodeId: string, nodeVaultFp: string, ts = Math.floor(Date.now() / 1000)): { ts: number; sig: string } {
	return { ts, sig: b64e(sodiumNow().crypto_sign_detached(utf8(trustMessage(nodeId, nodeVaultFp, ts)), signSecret)) };
}

export const verifyTrust = (nodeId: string, nodeVaultFp: string, ts: number, sigB64: string, signPubB64: string) =>
	sodiumNow().crypto_sign_verify_detached(b64d(sigB64), utf8(trustMessage(nodeId, nodeVaultFp, ts)), b64d(signPubB64));
