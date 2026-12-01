<script lang="ts">
	import { onMount } from 'svelte';

	type Trade = {
		id?: number;
		event_seq?: number;
		maker_order_id?: number;
		taker_order_id?: number;
		MakerOrderID?: number;
		TakerOrderID?: number;
		price?: number;
		qty?: number;
		Price?: number;
		Qty?: number;
		executed_at?: string;
	};

	type MarketEvent = {
		Seq: number;
		Trades: Trade[] | null;
		BestBidPrice: number;
		BestBidQty: number;
		HasBid: boolean;
		BestAskPrice: number;
		BestAskQty: number;
		HasAsk: boolean;
	};

	const API = 'http://localhost:8080';
	const WS_URL = 'ws://localhost:8080/ws';

	let connected = $state(false);
	let seq = $state(0);
	let bestBid = $state<{ price: number; qty: number } | null>(null);
	let bestAsk = $state<{ price: number; qty: number } | null>(null);
	let trades = $state<
		{ seq: number; makerId: number; takerId: number; price: number; qty: number; time: string }[]
	>([]);

	let side = $state<'BUY' | 'SELL'>('BUY');
	let priceInput = $state('100.50');
	let qtyInput = $state('10');
	let statusMsg = $state('');
	let simulating = $state(false);

	let spread = $derived(
		bestBid && bestAsk ? ((bestAsk.price - bestBid.price) / 100).toFixed(2) : '—'
	);

	function fmtPrice(paise: number) {
		return (paise / 100).toFixed(2);
	}

	async function loadInitialTrades() {
		try {
			const res = await fetch(`${API}/trades?limit=30`);
			if (!res.ok) return;
			const data: Trade[] = await res.json();
			trades = data.map((t) => ({
				seq: t.event_seq ?? 0,
				makerId: t.maker_order_id ?? 0,
				takerId: t.taker_order_id ?? 0,
				price: t.price ?? 0,
				qty: t.qty ?? 0,
				time: t.executed_at ? new Date(t.executed_at).toLocaleTimeString() : '—'
			}));
		} catch {
			statusMsg = 'Could not load historical trades (is Go server running on :8080?)';
		}
	}

	async function submitOrder(orderSide: 'BUY' | 'SELL', pricePaise: number, qty: number) {
		const res = await fetch(`${API}/orders`, {
			method: 'POST',
			headers: { 'Content-Type': 'application/json' },
			body: JSON.stringify({ side: orderSide, price: pricePaise, qty })
		});
		if (!res.ok) {
			const err = await res.json().catch(() => ({ error: 'order failed' }));
			throw new Error(err.error || 'order failed');
		}
	}

	async function handleOrderSubmit(e: SubmitEvent) {
		e.preventDefault();
		statusMsg = '';
		const pricePaise = Math.round(parseFloat(priceInput) * 100);
		const qty = parseInt(qtyInput, 10);
		if (!pricePaise || pricePaise <= 0 || !qty || qty <= 0) {
			statusMsg = 'Enter a valid positive price and quantity.';
			return;
		}
		try {
			await submitOrder(side, pricePaise, qty);
			statusMsg = `Submitted ${side} ${qty} @ ₹${fmtPrice(pricePaise)}`;
		} catch (err) {
			statusMsg = err instanceof Error ? err.message : 'Order failed';
		}
	}

	async function simulateBurst() {
		if (simulating) return;
		simulating = true;
		statusMsg = 'Streaming 40 simulated orders...';
		try {
			for (let i = 0; i < 40; i++) {
				const s = Math.random() > 0.5 ? 'BUY' : 'SELL';
				const offset = Math.floor(Math.random() * 7) - 3; // -3 to +3 ticks around 100.50
				const p = 10050 + offset * 5;
				const q = Math.floor(Math.random() * 15) + 1;
				await submitOrder(s, p, q);
			}
			statusMsg = 'Simulated 40 orders successfully.';
		} catch (err) {
			statusMsg = err instanceof Error ? err.message : 'Burst failed';
		} finally {
			simulating = false;
		}
	}

	onMount(() => {
		loadInitialTrades();

		const ws = new WebSocket(WS_URL);
		ws.onopen = () => (connected = true);
		ws.onclose = () => (connected = false);
		ws.onerror = () => (connected = false);
		ws.onmessage = (msg) => {
			const ev: MarketEvent = JSON.parse(msg.data);
			if (ev.Seq > seq) seq = ev.Seq;
			bestBid = ev.HasBid ? { price: ev.BestBidPrice, qty: ev.BestBidQty } : null;
			bestAsk = ev.HasAsk ? { price: ev.BestAskPrice, qty: ev.BestAskQty } : null;

			if (ev.Trades && ev.Trades.length > 0) {
				const now = new Date().toLocaleTimeString();
				const incoming = ev.Trades.map((t) => ({
					seq: ev.Seq,
					makerId: t.MakerOrderID ?? 0,
					takerId: t.TakerOrderID ?? 0,
					price: t.Price ?? 0,
					qty: t.Qty ?? 0,
					time: now
				}));
				trades = [...incoming.reverse(), ...trades].slice(0, 50);
			}
		};

		return () => ws.close();
	});
</script>

<div class="min-h-screen bg-slate-950 text-slate-100 p-6 font-mono">
	<div class="max-w-5xl mx-auto space-y-6">
		<!-- Header -->
		<header class="flex items-center justify-between border-b border-slate-800 pb-4">
			<div>
				<h1 class="text-2xl font-bold tracking-tight text-white">PulseBook</h1>
				<p class="text-xs text-slate-400">Single-Writer Go Limit Order Book &amp; Matching Engine</p>
			</div>
			<div class="flex items-center gap-4 text-xs">
				<span class="px-2.5 py-1 rounded bg-slate-900 border border-slate-800 text-slate-300">
					SEQ #{seq}
				</span>
				<span
					class="px-2.5 py-1 rounded border {connected
						? 'bg-emerald-950/60 border-emerald-700 text-emerald-300'
						: 'bg-rose-950/60 border-rose-700 text-rose-300'}"
				>
					{connected ? '● WS LIVE' : '○ DISCONNECTED'}
				</span>
			</div>
		</header>

		<!-- Top of Book Strip -->
		<section class="grid grid-cols-3 gap-4">
			<div class="rounded-lg bg-slate-900/80 border border-emerald-900/50 p-4">
				<div class="text-xs text-slate-400">BEST BID</div>
				<div class="text-2xl font-bold text-emerald-400 mt-1">
					{bestBid ? `₹${fmtPrice(bestBid.price)}` : '—'}
				</div>
				<div class="text-xs text-slate-400 mt-1">
					Qty: {bestBid ? bestBid.qty : 0}
				</div>
			</div>

			<div class="rounded-lg bg-slate-900/80 border border-slate-800 p-4 text-center">
				<div class="text-xs text-slate-400">SPREAD</div>
				<div class="text-2xl font-bold text-slate-200 mt-1">
					{spread === '—' ? '—' : `₹${spread}`}
				</div>
				<div class="text-xs text-slate-500 mt-1">Price-Time Priority</div>
			</div>

			<div class="rounded-lg bg-slate-900/80 border border-rose-900/50 p-4 text-right">
				<div class="text-xs text-slate-400">BEST ASK</div>
				<div class="text-2xl font-bold text-rose-400 mt-1">
					{bestAsk ? `₹${fmtPrice(bestAsk.price)}` : '—'}
				</div>
				<div class="text-xs text-slate-400 mt-1">
					Qty: {bestAsk ? bestAsk.qty : 0}
				</div>
			</div>
		</section>

		<!-- Main Grid: Order Ticket + Live Trade Tape -->
		<section class="grid grid-cols-1 md:grid-cols-3 gap-6">
			<!-- Order Ticket -->
			<div class="rounded-lg bg-slate-900/80 border border-slate-800 p-5 space-y-4">
				<h2 class="text-sm font-semibold text-slate-200 uppercase tracking-wider">Place Limit Order</h2>

				<div class="grid grid-cols-2 gap-2">
					<button
						type="button"
						onclick={() => (side = 'BUY')}
						class="py-2 rounded text-sm font-semibold transition {side === 'BUY'
							? 'bg-emerald-600 text-white'
							: 'bg-slate-800 text-slate-400 hover:text-white'}"
					>
						BUY
					</button>
					<button
						type="button"
						onclick={() => (side = 'SELL')}
						class="py-2 rounded text-sm font-semibold transition {side === 'SELL'
							? 'bg-rose-600 text-white'
							: 'bg-slate-800 text-slate-400 hover:text-white'}"
					>
						SELL
					</button>
				</div>

				<form onsubmit={handleOrderSubmit} class="space-y-3">
					<div>
						<label class="block text-xs text-slate-400 mb-1" for="price">Price (₹)</label>
						<input
							id="price"
							type="number"
							step="0.05"
							bind:value={priceInput}
							class="w-full rounded bg-slate-950 border border-slate-700 px-3 py-2 text-sm text-white focus:border-sky-500 focus:outline-none"
						/>
					</div>

					<div>
						<label class="block text-xs text-slate-400 mb-1" for="qty">Quantity</label>
						<input
							id="qty"
							type="number"
							step="1"
							bind:value={qtyInput}
							class="w-full rounded bg-slate-950 border border-slate-700 px-3 py-2 text-sm text-white focus:border-sky-500 focus:outline-none"
						/>
					</div>

					<button
						type="submit"
						class="w-full py-2.5 rounded font-semibold text-sm transition {side === 'BUY'
							? 'bg-emerald-600 hover:bg-emerald-500 text-white'
							: 'bg-rose-600 hover:bg-rose-500 text-white'}"
					>
						Submit {side} Order
					</button>
				</form>

				<div class="pt-3 border-t border-slate-800">
					<button
						type="button"
						disabled={simulating}
						onclick={simulateBurst}
						class="w-full py-2 rounded bg-sky-600/20 hover:bg-sky-600/30 border border-sky-700 text-sky-300 text-xs font-semibold transition disabled:opacity-50"
					>
						{simulating ? 'Simulating...' : '⚡ Simulate 40 Random Orders'}
					</button>
				</div>

				{#if statusMsg}
					<p class="text-xs text-slate-400 break-words">{statusMsg}</p>
				{/if}
			</div>

			<!-- Live Trade Tape -->
			<div class="md:col-span-2 rounded-lg bg-slate-900/80 border border-slate-800 p-5 flex flex-col">
				<div class="flex items-center justify-between mb-3">
					<h2 class="text-sm font-semibold text-slate-200 uppercase tracking-wider">
						Executed Trades (Live + PostgreSQL)
					</h2>
					<span class="text-xs text-slate-400">{trades.length} shown</span>
				</div>

				<div class="overflow-x-auto flex-1 max-h-[380px] overflow-y-auto">
					<table class="w-full text-left text-xs">
						<thead class="text-slate-400 border-b border-slate-800 sticky top-0 bg-slate-900">
							<tr>
								<th class="py-2 pr-3">Seq</th>
								<th class="py-2 pr-3">Maker</th>
								<th class="py-2 pr-3">Taker</th>
								<th class="py-2 pr-3 text-right">Price</th>
								<th class="py-2 pr-3 text-right">Qty</th>
								<th class="py-2 text-right">Time</th>
							</tr>
						</thead>
						<tbody class="divide-y divide-slate-800/60">
							{#if trades.length === 0}
								<tr>
									<td colspan="6" class="py-8 text-center text-slate-500">
										No fills yet — submit matching Buy/Sell orders or click Simulate.
									</td>
								</tr>
							{:else}
								{#each trades as t}
									<tr class="hover:bg-slate-800/40">
										<td class="py-2 pr-3 text-slate-400">#{t.seq}</td>
										<td class="py-2 pr-3 text-slate-300">#{t.makerId}</td>
										<td class="py-2 pr-3 text-slate-300">#{t.takerId}</td>
										<td class="py-2 pr-3 text-right text-sky-400 font-semibold">
											₹{fmtPrice(t.price)}
										</td>
										<td class="py-2 pr-3 text-right text-slate-200">{t.qty}</td>
										<td class="py-2 text-right text-slate-500">{t.time}</td>
									</tr>
								{/each}
							{/if}
						</tbody>
					</table>
				</div>
			</div>
		</section>
	</div>
</div>