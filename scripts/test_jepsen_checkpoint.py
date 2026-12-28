"""Pure fixtures for the Jepsen checkpoint adapter: never launch Barn, Jepsen or Elle."""
import contextlib
import copy
import io
import json
from pathlib import Path
import re
import shutil
import socket
import tempfile
import threading
import time
from types import SimpleNamespace
import unittest
from unittest.mock import patch

import jepsen_checkpoint as jc

# ROWS_CODE's reply: property-row objects #20-#23, keyed parent #11, holder
# #12 with its own map, holder #13 with a clear inherited slot.
LAYOUT = [20, 21, 22, 23, 11, 12, 13]
PROPS, KEYED = jc.FAMILIES["props"]["base"], jc.FAMILIES["keyed"]["base"]


def ok(value):
    return SimpleNamespace(success=True, value=value, error=None, error_message=None)


def native(code, message=None):
    return SimpleNamespace(success=False, value=None, error=SimpleNamespace(value=code), error_message=message)


class TxnCodeTests(unittest.TestCase):
    def test_appends_write_rows_and_ledger_in_one_task_and_reads_rows(self):
        code = jc.txn_code([["append", 3, 7], ["r", 3, None]])
        self.assertEqual(code, " ".join([
            "rows = #0.jepsen_rows;", "led = #0.jepsen_ledger;", "out = {};",
            "rows[3] = {@(maphaskey(rows, 3) ? rows[3] | {}), 7};",
            "led[3] = {@(maphaskey(led, 3) ? led[3] | {}), 7};",
            "out = {@out, (maphaskey(rows, 3) ? rows[3] | {})};",
            "#0.jepsen_rows = rows;", "#0.jepsen_ledger = led;", "return out;"]))

    def test_read_only_transaction_writes_nothing(self):
        code = jc.txn_code([["r", 1, None]])
        self.assertNotIn("#0.jepsen_rows =", code)
        self.assertNotIn("#0.jepsen_ledger =", code)

    def test_malformed_micro_operations_are_refused(self):
        for txn in ([["append", True, 1]], [["append", 1, "x"]], [["w", 1, 2]], [["r", 1, 5]], [["r", 1]]):
            with self.subTest(txn=txn):
                with self.assertRaises(ValueError):
                    jc.txn_code(txn)

    def test_observation_reads_every_listed_row_without_writing(self):
        layout = jc.parse_layout(LAYOUT)
        code = jc.observation_code([2, PROPS + 5, KEYED + 1], layout)
        self.assertEqual(code, jc.txn_code([["r", 2, None], ["r", PROPS + 5, None], ["r", KEYED + 1, None]], layout))
        self.assertNotIn("#0.jepsen_rows =", code)
        self.assertNotIn("add_property", code)
        self.assertNotIn("jm[20000001] =", code)

    def test_row_layout_is_seven_object_numbers(self):
        self.assertEqual(jc.parse_layout(LAYOUT), {"props": [20, 21, 22, 23], "parent": 11, "keyed": [12, 13]})
        for value in (LAYOUT[:6], LAYOUT + [1], [str(n) for n in LAYOUT], None):
            with self.subTest(value=value):
                with self.assertRaises(ValueError):
                    jc.parse_layout(value)

    def test_families_partition_keys_by_range(self):
        self.assertEqual([jc.family_of(key) for key in (0, 1000004, PROPS, PROPS + 1000003, KEYED + 7)],
                         ["smoke", "smoke", "props", "props", "keyed"])
        self.assertEqual(jc.family_of(3 * jc.FAMILY_SPAN), "effects")
        self.assertEqual(jc.family_of(4 * jc.FAMILY_SPAN), "authority")
        self.assertEqual(jc.family_of(5 * jc.FAMILY_SPAN), "topology")
        self.assertIsNone(jc.family_of(6 * jc.FAMILY_SPAN))
        with self.assertRaises(ValueError):
            jc.txn_code([["r", 6 * jc.FAMILY_SPAN, None]], jc.parse_layout(LAYOUT))
        with self.assertRaises(ValueError):  # effects rows need the generation's effects objects
            jc.txn_code([["r", 3 * jc.FAMILY_SPAN, None]], jc.parse_layout(LAYOUT))
        with self.assertRaises(ValueError):
            jc.txn_code([["r", PROPS, None]])  # property rows need the generation's layout

    def test_property_rows_read_and_append_their_own_property_directly(self):
        # Keys 10000005 and 10000002: objects 5 % 4 and 2 % 4 of the layout.
        code = jc.txn_code([["r", PROPS + 5, None], ["append", PROPS + 5, 9], ["r", PROPS + 5, None],
                            ["append", PROPS + 2, 3]], jc.parse_layout(LAYOUT))
        self.assertEqual(code, " ".join([
            "out = {};",
            "out = {@out, `#21.jp10000005 ! E_PROPNF => {}'};",
            "try #21.jp10000005 = {@#21.jp10000005, 9}; "
            "except (E_PROPNF) add_property(#21, \"jp10000005\", {9}, {#0, \"r\"}); endtry",
            "out = {@out, `#21.jp10000005 ! E_PROPNF => {}'};",
            "try #22.jp10000002 = {@#22.jp10000002, 3}; "
            "except (E_PROPNF) add_property(#22, \"jp10000002\", {3}, {#0, \"r\"}); endtry",
            "return out;"]))

    def test_keyed_rows_by_mode(self):
        layout = jc.parse_layout(LAYOUT)
        txn = [["r", KEYED + 1, None], ["append", KEYED + 1, 4]]  # odd key: the inherited-slot holder #13
        self.assertEqual(jc.txn_code(txn, layout, 4), " ".join([
            "out = {};", "out = {@out, (maphaskey(#13.jm, 20000001) ? #13.jm[20000001] | {})};",
            "#13.jm[20000001] = {@(maphaskey(#13.jm, 20000001) ? #13.jm[20000001] | {}), 4};", "return out;"]))
        self.assertEqual(jc.txn_code(txn, layout, 7), jc.txn_code(txn, layout, 4))
        self.assertEqual(jc.txn_code(txn, layout, 1), " ".join([
            "out = {};", "out = {@out, `#13.jm[20000001] ! E_RANGE => {}'};",
            "#13.jm[20000001] = {@`#13.jm[(#13.jm[20000001] = {}) == {} ? 20000001 | 20000001] "
            "! E_RANGE => {}', 4};", "return out;"]))
        self.assertEqual(jc.txn_code(txn, layout, 2), " ".join([
            "out = {};", "m = #13.jm; out = {@out, (maphaskey(m, 20000001) ? m[20000001] | {})};",
            "m = #13.jm; m[20000001] = {@(maphaskey(m, 20000001) ? m[20000001] | {}), 4}; #13.jm = m;",
            "return out;"]))

    def test_keyed_fixture_is_the_generated_code(self):
        # vm/jepsen_keyed_rows_test.go runs these: the keyed pair on two entries
        # of one map both commit, the whole-map pair loses validation.
        fixture = json.loads((Path(jc.__file__).parent / "testdata" / "jepsen_keyed_txns.json").read_text())
        self.assertEqual(fixture["layout"], LAYOUT)
        layout = jc.parse_layout(fixture["layout"])
        self.assertEqual([case["name"] for case in fixture["cases"]], ["keyed", "whole-map"])
        for case in fixture["cases"]:
            for row in case["txns"]:
                with self.subTest(case=case["name"], op_id=row["op_id"]):
                    self.assertEqual(jc.txn_code(row["txn"], layout, row["op_id"]), row["code"])

    def test_keyed_modes_touch_the_map_only_through_keyed_shapes(self):
        # The compiler emits keyed access only for o.jm[K], maphaskey(o.jm, K)
        # and o.jm[K] = v (compiler/lower_expressions.go compileIndex and
        # keyedMaphaskeyProperty, compiler/lower_assignments.go
        # compileIndexAssign); any other mention of o.jm is a whole read.
        layout = jc.parse_layout(LAYOUT)
        txn = [["r", KEYED, None], ["append", KEYED, 1], ["r", KEYED + 1, None], ["append", KEYED + 3, 2]]
        for op_id in (0, 1, 3):
            code = jc.txn_code(txn, layout, op_id)
            with self.subTest(op_id=op_id):
                mentions = re.findall(r"(maphaskey\()?(#1[23]\.jm)(.)", code)
                self.assertTrue(mentions)
                self.assertTrue(all(call or after == "[" for call, _, after in mentions), mentions)
                self.assertNotIn("jepsen_rows", code)
                self.assertNotIn("jepsen_ledger", code)
        self.assertIn("m = #12.jm;", jc.txn_code(txn, layout, 2))

    def test_new_families_never_touch_the_common_rows_or_ledger(self):
        layout = jc.parse_layout(LAYOUT)
        for op_id in range(4):
            code = jc.txn_code([["append", PROPS + 1, 1], ["r", KEYED, None], ["append", KEYED, 2]], layout, op_id)
            self.assertNotIn("#0.", code)


class OutcomeTests(unittest.TestCase):
    def test_reads_fill_in_order_and_appends_echo(self):
        txn = [["r", 1, None], ["append", 1, 4], ["r", 2, None]]
        self.assertEqual(jc.complete_txn(txn, ok([[1, 2], []])),
                         {"type": "ok", "value": [["r", 1, [1, 2]], ["append", 1, 4], ["r", 2, []]]})

    def test_native_error_is_unknown_with_code_and_message(self):
        reply = jc.complete_txn([["append", 1, 2]], native("E_PERM", "Permission denied"))
        self.assertEqual(reply, {"type": "info", "error": {"kind": "native-error", "code": "E_PERM",
                                                           "message": "Permission denied"}})

    def test_reply_shape_mismatch_is_unknown_not_ok(self):
        txn = [["r", 1, None]]
        for value in ([], [[1], [2]], [["1"]], [[True]], "E_TYPE", None, [1]):
            with self.subTest(value=value):
                reply = jc.complete_txn(txn, ok(value))
                self.assertEqual(reply["type"], "info")
                self.assertEqual(reply["error"]["kind"], "malformed-response")

    def test_ledger_must_be_integer_lists_by_integer_key(self):
        self.assertEqual(jc.parse_ledger({1: [2, 3], 4: []}), {1: [2, 3], 4: []})
        for value in ([], {"1": [2]}, {1: [True]}, {1: 2}, None):
            with self.subTest(value=value):
                with self.assertRaises(ValueError):
                    jc.parse_ledger(value)
        self.assertEqual(jc.ledger_from_json(jc.ledger_json({2: [1], 1: [5]})), {1: [5], 2: [1]})


class FakeSocket:
    def __init__(self, chunks):
        self.chunks = list(chunks)

    def recv(self, size):
        return self.chunks.pop(0) if self.chunks else b""


class FakeSocketTransport:
    """The parts of SocketTransport._receive the recording override relies on."""

    def __init__(self, chunks):
        self.sock = FakeSocket(chunks)

    def _receive(self):
        lines = []
        while True:
            data = self.sock.recv(4096)
            if not data:
                break
            lines.append(data.decode())
            if data.endswith(b"SUFFIX"):
                break
        return "".join(lines) or None


class RecordingTransportTests(unittest.TestCase):
    def test_complete_frame_is_returned_and_recorded(self):
        transport = jc.recording_transport_class(FakeSocketTransport)([b"{1, 2}", b"SUFFIX"])
        sock = transport.sock
        self.assertEqual(transport._receive(), "{1, 2}SUFFIX")
        self.assertEqual(transport.last_raw, "{1, 2}SUFFIX")
        self.assertIs(transport.sock, sock)

    def test_peer_close_before_frame_end_is_never_a_reply(self):
        for chunks in ([], [b"{1, "]):
            with self.subTest(chunks=chunks):
                transport = jc.recording_transport_class(FakeSocketTransport)(chunks)
                sock = transport.sock
                with self.assertRaises(ConnectionError):
                    transport._receive()
                self.assertEqual(transport.last_raw, "{1, " if chunks else None)
                self.assertIs(transport.sock, sock)


class FakeTransport:
    def __init__(self, port, script):
        self.port, self.script, self.last_raw, self.closed = port, script, None, False

    def connect(self, user):
        if self.script.get("connect"):
            raise self.script["connect"]

    def execute(self, code):
        self.script.setdefault("codes", []).append((self.port, code))
        outcome = self.script["execute"](self.port, code)
        if isinstance(outcome, Exception):
            raise outcome
        self.last_raw = repr(outcome.value)
        return outcome

    def disconnect(self):
        self.closed = True


class FakeCampaign:
    """What ClientSession uses of Campaign: live generation, journal, touched keys."""

    def __init__(self, live, factory):
        self.lock, self.live, self.transport_factory = threading.Lock(), live, factory
        self.events, self.touched, self.layouts = [], {}, {}
        self.armed, self.done, self.late = None, [], []

    def journal(self, row):
        self.events.append(dict(row))

    def take_transport_fault(self, op_id, generation):
        fault, self.armed = self.armed, None
        if fault is not None:
            self.events.append({"event": "transport-fault-applied", "kind": fault["kind"], "id": op_id})
        return fault

    def completed(self, op_id, reply, sent_ns):
        self.done.append((op_id, reply["type"], sent_ns))

    def late_reader(self, transport, op_id, generation):
        self.late.append((transport, op_id, generation))

    def phase(self):
        return {"fault_seq": 3, "fault": None, "paused": False}

    def touch(self, generation, keys):
        self.touched.setdefault(generation, set()).update(keys)


class SessionTests(unittest.TestCase):
    def session(self, live, script):
        made = []
        def factory(port):
            made.append(FakeTransport(port, script))
            return made[-1]
        campaign = FakeCampaign(live, factory)
        return jc.ClientSession(campaign), campaign, made

    def test_no_live_generation_is_an_unsent_failure(self):
        session, campaign, made = self.session(None, {})
        self.assertEqual(session.txn(1, 0, [["append", 1, 1]]),
                         {"type": "fail", "generation": None, "error": {"kind": "no-live-generation"}})
        self.assertEqual(made, [])
        self.assertEqual([row["event"] for row in campaign.events], ["request", "complete"])

    def test_login_failure_is_failure_because_the_transaction_was_not_sent(self):
        session, campaign, made = self.session((2, 9000), {"connect": ConnectionRefusedError("refused")})
        reply = session.txn(1, 0, [["append", 1, 1]])
        self.assertEqual((reply["type"], reply["generation"], reply["error"]["kind"]), ("fail", 2, "connect"))
        self.assertTrue(made[0].closed)
        self.assertNotIn("send", [row["event"] for row in campaign.events])

    def test_timeout_or_reset_after_send_is_unknown_and_drops_the_connection(self):
        for error in (socket.timeout("timed out"), ConnectionError("closed"), BrokenPipeError()):
            with self.subTest(error=error):
                session, campaign, made = self.session((1, 9000), {"execute": lambda port, code, e=error: e})
                reply = session.txn(4, 0, [["append", 1, 1]])
                self.assertEqual((reply["type"], reply["generation"], reply["error"]["kind"]),
                                 ("info", 1, "transport"))
                self.assertIsNone(session.transport)
                self.assertEqual([(row["event"], row.get("type")) for row in campaign.events],
                                 [("request", None), ("send", None), ("complete", "info")])
                timed_out = isinstance(error, socket.timeout)
                # A timed-out stream goes, still open, to the late reader; any
                # other failure closes it.
                self.assertEqual(made[0].closed, not timed_out)
                self.assertEqual(campaign.late, [(made[0], 4, 1)] if timed_out else [])
                self.assertEqual(len(made[0].script["codes"]), 1)  # never retried

    def test_send_is_journaled_with_generation_code_and_phase_before_execute(self):
        seen = []
        session, campaign, _ = self.session((1, 9000), {"execute": lambda port, code: (
            seen.append([row["event"] for row in campaign.events]), ok([[5]]))[1]})
        session.txn(7, 3, [["r", 2, None]])
        self.assertEqual(seen, [["request", "send"]])
        request, send, complete = campaign.events
        self.assertEqual((request["id"], request["client"], request["value"]), (7, 3, [["r", 2, None]]))
        self.assertEqual((send["id"], send["generation"], send["port"], send["code"], send["phase"]),
                         (7, 1, 9000, jc.txn_code([["r", 2, None]]),
                          {"fault_seq": 3, "fault": None, "paused": False}))
        self.assertEqual((complete["id"], complete["type"], complete["value"], complete["raw"]),
                         (7, "ok", [["r", 2, [5]]], "[[5]]"))
        self.assertEqual(campaign.touched, {1: {2}})

    def test_ok_carries_generation_and_raw_and_reconnects_on_new_generation(self):
        session, campaign, made = self.session((1, 9000), {"execute": lambda port, code: ok([[5]])})
        reply = session.txn(1, 0, [["r", 1, None]])
        self.assertEqual(reply, {"type": "ok", "value": [["r", 1, [5]]], "generation": 1, "raw": "[[5]]"})
        session.txn(2, 0, [["r", 1, None]])
        self.assertEqual(len(made), 1)
        campaign.live = (2, 9001)
        session.txn(3, 0, [["r", 1, None]])
        self.assertEqual([t.port for t in made], [9000, 9001])
        self.assertTrue(made[0].closed)

    def test_row_family_code_uses_the_live_generation_layout_and_operation_id(self):
        script = {"execute": lambda port, code: ok([[1]])}
        session, campaign, _ = self.session((2, 9000), script)
        campaign.layouts = {1: [99] * 7, 2: jc.parse_layout(LAYOUT)}
        txn = [["r", KEYED, None]]
        session.txn(6, 0, txn)
        self.assertEqual(script["codes"], [(9000, jc.txn_code(txn, jc.parse_layout(LAYOUT), 6))])
        self.assertIn("m = #12.jm;", script["codes"][0][1])


REPLY = b"PREFIX\n[[1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12]]\nSUFFIX\n"


class MiniSocketTransport:
    """The SocketTransport surface RecordingTransport overrides (_send,
    _receive, execute), over a real socket."""

    def __init__(self, sock):
        self.sock = sock

    def _send(self, message):
        self.sock.sendall((message + "\n").encode())

    def _receive(self):
        buffer = b""
        while b"SUFFIX\n" not in buffer:
            data = self.sock.recv(4096)
            if not data:
                break
            buffer += data
        return buffer.decode() or None

    def execute(self, code):
        self._send(f"; {code}")
        raw = self._receive()
        return ok(json.loads(raw.split("\n")[1]))

    def connect(self, user):
        pass

    def disconnect(self):
        self.sock.close()


def peer(reply=REPLY, delay=0.0, timeout=2.0):
    """A socketpair: our end (read timeout timeout) and a server thread that
    records the request line, replies after delay, then reads to EOF."""
    ours, theirs = socket.socketpair()
    ours.settimeout(timeout)
    got = {"lines": []}

    def serve():
        with theirs:
            data = b""
            while b"\n" not in data:
                chunk = theirs.recv(4096)
                if not chunk:
                    return
                data += chunk
            got["lines"].append(data.split(b"\n")[0].decode())
            time.sleep(delay)
            try:
                theirs.sendall(reply)
                while theirs.recv(4096):
                    pass
            except OSError:
                pass

    thread = threading.Thread(target=serve, daemon=True)
    thread.start()
    got["thread"] = thread
    return ours, got


class TransportFaultSocketTests(unittest.TestCase):
    """Each transport kind on a real socket through RecordingTransport."""

    def transport(self, **options):
        sock, got = peer(**options)
        transport = jc.recording_transport_class(MiniSocketTransport)(sock)
        self.addCleanup(sock.close)
        return transport, got

    def test_no_fault_and_slow_reader_read_the_whole_reply(self):
        for fault in (None, "slow-reader"):
            with self.subTest(fault=fault):
                transport, got = self.transport()
                transport.fault = fault
                self.assertEqual(transport.execute("return 1;").value, [list(range(1, 13))])
                self.assertEqual(transport.last_raw, REPLY.decode())
                got["thread"].join(2)
                self.assertEqual(got["lines"], ["; return 1;"])

    def test_in_flight_faults_fail_after_the_request_reached_the_server(self):
        for fault, detail in (("disconnect-after-send", "immediately"), ("lose-reply", "with the reply readable")):
            with self.subTest(fault=fault):
                transport, got = self.transport()
                transport.fault = fault
                with self.assertRaisesRegex(ConnectionError, f"injected {fault} after the request was sent, {detail}"):
                    transport.execute("return 1;")
                got["thread"].join(2)
                self.assertEqual(got["lines"], ["; return 1;"])  # sent: the outcome is unknown

    def test_truncated_reply_keeps_only_the_bytes_read(self):
        transport, got = self.transport()
        transport.fault = "truncate-reply"
        with self.assertRaisesRegex(ConnectionError, "injected reply truncation after 8 bytes"):
            transport.execute("return 1;")
        self.assertEqual(transport.last_raw, REPLY[:jc.TRUNCATE_BYTES].decode())
        got["thread"].join(2)
        self.assertEqual(got["lines"], ["; return 1;"])

    def test_a_timed_out_read_leaves_the_late_reply_for_receive_late(self):
        transport, got = self.transport(delay=0.4, timeout=0.1)
        with self.assertRaises(socket.timeout):
            transport.execute("return 1;")
        self.assertIsNone(transport.last_raw)
        self.assertEqual(transport.receive_late(2.0), REPLY.decode())
        self.assertEqual(transport.last_raw, REPLY.decode())


class TransportSessionTests(unittest.TestCase):
    session = SessionTests.session

    def test_pre_send_fault_is_failure_with_no_send_and_the_next_transaction_reconnects(self):
        session, campaign, made = self.session((1, 9000), {"execute": lambda port, code: ok([[5]])})
        session.txn(1, 0, [["r", 1, None]])
        campaign.armed = {"kind": "pre-send", "fault_seq": 5}
        reply = session.txn(2, 0, [["append", 1, 3]])
        self.assertEqual(reply, {"type": "fail", "generation": 1,
                                 "error": {"kind": "injected-pre-send", "fault_seq": 5}})
        self.assertTrue(made[0].closed)
        self.assertEqual([(row["event"], row.get("id")) for row in campaign.events[3:]],
                         [("request", 2), ("transport-fault-applied", 2), ("complete", 2)])
        self.assertEqual(campaign.touched, {1: {1}})  # the unsent append's key was never touched
        self.assertEqual(session.txn(3, 0, [["r", 1, None]])["type"], "ok")
        self.assertEqual(len(made), 2)
        self.assertEqual([(op_id, kind, sent is None) for op_id, kind, sent in campaign.done],
                         [(1, "ok", False), (2, "fail", True), (3, "ok", False)])

    def test_in_flight_fault_is_unknown_and_reaches_execute(self):
        seen = []
        def execute(port, code):
            seen.append(made[-1].fault)
            return ConnectionError("injected disconnect-after-send after the request was sent")
        session, campaign, made = self.session((1, 9000), {"execute": execute})
        campaign.armed = {"kind": "disconnect-after-send", "fault_seq": 6}
        reply = session.txn(4, 0, [["append", 1, 3]])
        self.assertEqual(seen, ["disconnect-after-send"])
        self.assertEqual((reply["type"], reply["error"]["kind"], reply["error"]["transport_fault"]),
                         ("info", "transport", "disconnect-after-send"))
        send = next(row for row in campaign.events if row["event"] == "send")
        self.assertEqual(send["transport_fault"], "disconnect-after-send")
        self.assertTrue(made[0].closed)
        self.assertIsNone(made[0].fault)

    def test_a_late_reply_cannot_answer_a_newer_request(self):
        """Operation 1 times out on its stream; operation 2 gets a fresh stream
        and its own reply; operation 1's late reply is read from the old stream
        and attributed to operation 1 only."""
        replies = iter([(b"PREFIX\n[[1]]\nSUFFIX\n", 0.4), (b"PREFIX\n[[2]]\nSUFFIX\n", 0.0)])
        socks = []
        def factory(port):
            reply, delay = next(replies)
            sock, _ = peer(reply=reply, delay=delay, timeout=0.15)
            socks.append(sock)
            return jc.recording_transport_class(MiniSocketTransport)(sock)
        campaign = FakeCampaign((1, 9000), factory)
        session = jc.ClientSession(campaign)
        first = session.txn(1, 0, [["r", 1, None]])
        self.assertEqual((first["type"], first["error"]["kind"]), ("info", "transport"))
        self.assertIn("timed out", first["error"]["message"])
        second = session.txn(2, 0, [["r", 1, None]])
        self.assertEqual(second["value"], [["r", 1, [2]]])
        [(stream, op_id, generation)] = campaign.late
        self.assertEqual((op_id, generation), (1, 1))
        self.assertIsNot(stream, session.transport)
        self.assertEqual(stream.receive_late(2.0), "PREFIX\n[[1]]\nSUFFIX\n")
        for sock in socks:
            sock.close()


def op(process, kind, value, generation=None, error=None, op_id=None):
    row = {"process": process, "type": kind, "f": "txn", "value": value}
    if kind != "invoke":
        row["generation"] = generation
        if op_id is not None:
            row["op-id"] = op_id
    if error:
        row["error"] = {"kind": error}
    return row


class SplitTests(unittest.TestCase):
    def test_pairs_follow_their_completion_generation_in_history_order(self):
        history = [op(0, "invoke", [["append", 1, 1]]), op(1, "invoke", [["append", 1, 2]]),
                   {"process": "nemesis", "type": "info", "f": "crash", "value": None},
                   op(0, "ok", [["append", 1, 1]], 0), op(1, "info", [["append", 1, 2]], 0, "transport"),
                   op(2, "invoke", [["r", 1, None]]), op(2, "fail", [["r", 1, None]], None, "no-live-generation"),
                   op(2, "invoke", [["r", 1, None]]), op(2, "ok", [["r", 1, []]], 1)]
        buckets, counts = jc.split_generations(history)
        self.assertEqual(buckets[0], [history[0], history[1], history[3], history[4]])
        self.assertEqual(buckets[1], [history[7], history[8]])
        self.assertEqual(counts, {"nemesis": 1, "unsent": 1})

    def test_unplaceable_or_unpaired_operations_refuse_to_split(self):
        cases = {"no generation": [op(0, "invoke", []), op(0, "info", [], None, "adapter-timeout")],
                 "unpaired": [op(0, "invoke", [])],
                 "orphan": [op(0, "ok", [], 0)],
                 "double": [op(0, "invoke", []), op(0, "invoke", [])]}
        for name, history in cases.items():
            with self.subTest(name=name):
                with self.assertRaises(ValueError):
                    jc.split_generations(history)

    def test_elle_history_matches_the_recorder_edn_form(self):
        ops = [op(3, "invoke", [["append", 1, 2], ["r", 1, None]]),
               op(3, "ok", [["append", 1, 2], ["r", 1, [2]]], 0)]
        self.assertEqual(jc.elle_history(ops),
                         "{:index 0 :process 3 :type :invoke :f :txn :value [[:append 1 2] [:r 1 nil]]}\n"
                         "{:index 1 :process 3 :type :ok :f :txn :value [[:append 1 2] [:r 1 [2]]]}\n")


class FinalLiveAppendTests(unittest.TestCase):
    def test_uses_only_writes_sent_in_this_generation_and_preserves_unknowns(self):
        prop, keyed = (jc.FAMILIES[name]["base"] for name in ("props", "keyed"))
        acknowledged = [["append", prop, 3]]
        unknown = [["append", keyed, 4], ["append", keyed, 5]]
        journal = [
            {"event": "request", "id": 1, "value": acknowledged},
            {"event": "send", "id": 1, "generation": 7, "monotonic_ns": 1},
            {"event": "complete", "id": 1, "type": "ok", "value": acknowledged, "monotonic_ns": 2},
            {"event": "request", "id": 2, "value": unknown},
            {"event": "send", "id": 2, "generation": 7, "monotonic_ns": 3},
            {"event": "complete", "id": 2, "type": "info", "monotonic_ns": 4},
            {"event": "request", "id": 3, "value": [["append", prop, 6]]},
            {"event": "complete", "id": 3, "type": "fail", "monotonic_ns": 4},
            {"event": "request", "id": 4, "value": [["append", prop, 7]]},
            {"event": "send", "id": 4, "generation": 6, "monotonic_ns": 1},
        ]
        observation = {"event": "observation", "reason": "checkpoint", "generation": 7, "ok": True,
                       "keys": [prop, keyed], "started_ns": 10}
        for values, expected in (([[3], []], []), ([[3], [4, 5]], []),
                                 ([[], []], ["lost-live-update"]), ([[3, 3], []], ["duplicate-token"]),
                                 ([[3, 6, 7], []], ["never-sent-token", "never-sent-token"]),
                                 ([[3], [5]], ["partial-transaction"])):
            with self.subTest(values=values):
                records, findings = jc.live_append_checks([dict(observation, value=values)], journal)
                self.assertEqual(records[0]["indeterminate"], 1)
                self.assertEqual(records[0]["witnesses"], expected)
                self.assertEqual([witness for _, witness, _ in findings], expected)
        _, findings = jc.live_append_checks([dict(observation, keys=[], value=[])], journal)
        self.assertEqual([witness for _, witness, _ in findings], ["live-observation-coverage"])
        _, findings = jc.live_append_checks([dict(observation, started_ns=2, value=[[3], []])], journal)
        self.assertEqual([witness for _, witness, _ in findings], ["live-observation-coverage"])


class DurabilityTests(unittest.TestCase):
    def test_baseline_prefix_and_attempted_suffix_pass(self):
        self.assertEqual(jc.durability_violations({1: [1, 2]}, {1: [1, 2, 3], 2: [9]}, {(1, 2)},
                                                  {(1, 3), (2, 9)}), [])

    def test_corrupted_lost_reordered_resurrected_or_duplicated_tokens_fail(self):
        baseline, acked, attempted = {1: [1, 2], 2: [5]}, {(1, 1), (1, 2), (2, 5)}, {(1, 3)}
        cases = {"lost key": {1: [1, 2]},
                 "truncated": {1: [1], 2: [5]},
                 "reordered": {1: [2, 1], 2: [5]},
                 "corrupt token": {1: [1, 2, 99], 2: [5]},
                 "duplicate": {1: [1, 2, 3, 3], 2: [5]},
                 "foreign key": {1: [1, 2], 2: [5], 7: [1]}}
        for name, recovered in cases.items():
            with self.subTest(name=name):
                self.assertTrue(jc.durability_violations(baseline, recovered, acked, attempted))

    def test_acknowledged_token_missing_fails_even_without_a_baseline_entry(self):
        problems = jc.durability_violations({}, {}, {(4, 8)}, set())
        self.assertEqual(problems, ["key 4: token 8 acknowledged before the checkpoint is missing"])

    def test_comparisons_use_only_generations_since_the_checkpoint(self):
        buckets = {0: [op(0, "ok", [["append", 1, 1]], 0), op(1, "info", [["append", 1, 7]], 0)],
                   1: [op(0, "ok", [["append", 1, 2]], 1)],
                   2: [op(0, "info", [["append", 1, 3]], 2)]}
        lifecycle = [{"event": "admit", "generation": 0, "kind": "initial", "baseline": None, "recovered": {}},
                     {"event": "admit", "generation": 2, "kind": "checkpoint", "baseline_generation": 1,
                      "baseline": {"1": [1, 2]}, "recovered": {"1": [1, 2]}},
                     {"event": "admit", "generation": 3, "kind": "crash", "baseline_generation": 1,
                      "baseline": {"1": [1, 2]}, "recovered": {"1": [1, 2, 3, 7]}}]
        rows = jc.checkpoint_comparisons(buckets, lifecycle)
        self.assertEqual([(row["generation"], row["kind"]) for row in rows], [(2, "checkpoint"), (3, "crash")])
        self.assertEqual(rows[0]["violations"], [])
        self.assertEqual(rows[0]["acknowledged_tokens"], 1)
        # Token 3 was attempted after the checkpoint; token 7 only before it.
        self.assertEqual(rows[1]["violations"],
                         ["key 1: recovered token 7 was never attempted after the checkpoint"])


class Run:
    """A synthetic campaign directory: Jepsen history, adapter journal, lifecycle, logs, provenance."""

    def __init__(self):
        self.history, self.journal, self.lifecycle = [], [], []
        self.logs, self.server_logs = {}, {}
        self.next_id = 0
        self.provenance = {"fixture": "synthetic"}

    def client(self, process, generation, txn, completed=None, kind="ok", error=None):
        """One client operation, journaled the way ClientSession journals it."""
        self.next_id += 1
        op_id = self.next_id
        value = completed if kind == "ok" else txn
        self.history.append(op(process, "invoke", txn))
        self.history.append(op(process, kind, value, generation, error, op_id))
        self.journal.append({"event": "request", "id": op_id, "client": process, "value": txn})
        if generation is not None:
            self.journal.append({"event": "send", "id": op_id, "generation": generation, "port": 9000,
                                 "code": jc.txn_code(txn, jc.parse_layout(LAYOUT), op_id),
                                 "phase": {"fault_seq": 0, "fault": None,
                                                                     "paused": False}})
        done = {"event": "complete", "id": op_id, "type": kind, "generation": generation}
        if kind == "ok":
            done["value"] = value
        if error:
            done["error"] = {"kind": error}
        self.journal.append(done)
        return op_id

    def event(self, **row):
        self.lifecycle.append(row)
        return row

    def admit(self, generation, kind, baseline_generation, baseline, recovered, probe=True):
        self.event(event="admit", generation=generation, kind=kind, baseline_generation=baseline_generation,
                   baseline=baseline, recovered=recovered)
        self.logs[generation] = [{"level": "INFO", "msg": "database loaded"},
                                 {"level": "WARN", "msg": "repaired object reference", "src": "startup_repair"}]
        self.server_logs[generation] = 'time=now level=INFO msg="database loaded"\n'
        if probe:
            self.probe(generation, "launch")

    def probe(self, generation, reason, ok=True):
        return self.event(event="probe", generation=generation, reason=reason, ok=ok,
                          failed_attempts=[] if ok else ["ConnectionRefusedError: refused"],
                          deadline_seconds=30.0)

    def observe(self, generation, reason, keys, value, ok=True):
        return self.event(event="observation", generation=generation, reason=reason, keys=keys,
                          value=value if ok else None, ok=ok, deadline_seconds=30.0,
                          failed_attempts=[] if ok else ["TimeoutError: timed out"])

    def crash(self, generation, exit_code=-9):
        return self.event(event="crash", generation=generation, result={"exit_code": exit_code, "forced": True})

    def checkpoint(self, generation, baseline, verified=True):
        return self.event(event="checkpoint", generation=generation, baseline=baseline,
                          result={"exit_code": 0, "final_checkpoint": {"verified": verified}})

    def write(self, root):
        root.mkdir(parents=True, exist_ok=True)
        for name, rows in (("history.jsonl", self.history), ("journal.jsonl", self.journal),
                           ("lifecycle.jsonl", self.lifecycle)):
            if rows is not None:
                (root / name).write_text("".join(json.dumps(row) + "\n" for row in rows), encoding="utf-8")
        if self.provenance is not None:
            (root / "provenance.json").write_text(json.dumps(self.provenance), encoding="utf-8")
        for generation, records in self.logs.items():
            directory = root / f"gen-{generation:03d}"
            (directory / "logs").mkdir(parents=True, exist_ok=True)
            if records is not None:
                (directory / "logs" / "latest.jsonl").write_text(
                    "".join(json.dumps(row) + "\n" for row in records), encoding="utf-8")
            if self.server_logs.get(generation) is not None:
                (directory / "server.log").write_text(self.server_logs[generation], encoding="utf-8")
        return root


def healthy_run():
    """The fixed scenario: pause/resume, checkpoint, crash, final checkpoint, each with its evidence."""
    run = Run()
    run.admit(0, "initial", None, None, {})
    run.client(0, 0, [["append", 1, 1], ["r", 1, None]], [["append", 1, 1], ["r", 1, [1]]])
    run.event(event="pause", generation=0, observed_state="T")
    run.event(event="resume", generation=0)
    run.probe(0, "resume")
    run.client(1, 0, [["append", 1, 2]], kind="info", error="transport")  # Barn never replied
    run.observe(0, "checkpoint", [1], [[1, 2]])
    run.checkpoint(0, {"1": [1, 2]})
    run.admit(1, "checkpoint", 0, {"1": [1, 2]}, {"1": [1, 2]})
    run.client(9, 1, [["append", 1, 3], ["r", 1, None]], [["append", 1, 3], ["r", 1, [3]]])
    run.observe(1, "crash", [1], [[3]])
    run.crash(1)
    run.admit(2, "crash", 0, {"1": [1, 2]}, {"1": [1, 2]})
    run.client(9, 2, [["append", 1, 4], ["r", 1, None]], [["append", 1, 4], ["r", 1, [4]]])
    run.event(event="resume", generation=2)
    run.probe(2, "resume")
    run.observe(2, "checkpoint", [1], [[4]])
    run.checkpoint(2, {"1": [1, 2, 4]})
    run.admit(3, "checkpoint", 2, {"1": [1, 2, 4]}, {"1": [1, 2, 4]})
    return run


def family_run(keyed_write_after_crash=True):
    """healthy_run with property and keyed rows selected, each read and appended in every client generation."""
    run = Run()
    run.provenance = {"fixture": "synthetic", "parameters": {"workloads": ["smoke", "props", "keyed"]}}
    for row in healthy_run().lifecycle:
        run.lifecycle.append(row)
    base = healthy_run()
    run.history, run.journal, run.logs, run.server_logs = [], [], base.logs, base.server_logs
    smoke = {0: [[["append", 1, 1], ["r", 1, None]], [["append", 1, 1], ["r", 1, [1]]]],
             1: [[["append", 1, 3], ["r", 1, None]], [["append", 1, 3], ["r", 1, [3]]]],
             2: [[["append", 1, 4], ["r", 1, None]], [["append", 1, 4], ["r", 1, [4]]]]}
    for generation in (0, 1, 2):
        run.client(0, generation, *smoke[generation])
        for process, base_key in ((20, PROPS), (21, KEYED)):
            key = base_key + generation
            if base_key == KEYED and generation == 2 and not keyed_write_after_crash:
                run.client(process, generation, [["r", key, None]], [["r", key, []]])
                continue
            run.client(process, generation, [["append", key, 7], ["r", key, None]], [["append", key, 7], ["r", key, [7]]])
    return run


class AnalyzeTests(unittest.TestCase):
    def directory(self, run):
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        return run.write(Path(temporary.name))

    def elle(self, verdict="true", code=0):
        def run(command, log):
            return code, f"{command[-1]} {verdict}\n"
        return patch.object(jc.check_elle, "run", side_effect=run)

    def analyze(self, run, **elle):
        root = self.directory(run)
        with self.elle(**elle):
            results, findings = jc.analyze(root, root, Path("elle.jar"), "java")
        return results, findings, root

    def classes(self, findings):
        return {(finding["class"], finding["message"]) for finding in findings}

    def assertFinding(self, findings, kind, fragment):
        matches = [f for f in findings if f["class"] == kind and fragment in f["message"]]
        self.assertTrue(matches, f"no {kind} finding containing {fragment!r} in {findings}")

    def test_complete_healthy_run_has_no_findings_and_keeps_unknowns(self):
        results, findings, root = self.analyze(healthy_run())
        self.assertEqual(findings, [])
        self.assertEqual(jc.verdict_of(findings), "healthy")
        self.assertEqual(results["outcomes"], {"ok": 3, "info:transport": 1})
        self.assertEqual(results["missing_obligations"], [])
        self.assertEqual([(row["generation"], row["verdict"]) for row in results["elle"]],
                         [(0, "true"), (1, "true"), (2, "true")])
        self.assertEqual([len(row["violations"]) for row in results["checkpoints"]], [0, 0, 0])
        edn = (root / "gen-000.edn").read_text()
        self.assertIn(":process 1 :type :info :f :txn :value [[:append 1 2]]", edn)
        # The final observation is a read-only transaction of the same generation.
        self.assertIn(f":process {jc.OBSERVER_PROCESS} :type :ok :f :txn :value [[:r 1 [1 2]]]", edn)

    def test_selected_families_each_count_reads_and_writes_and_stay_out_of_the_ledger_check(self):
        results, findings, root = self.analyze(family_run())
        # Property and keyed tokens are not mirrored in #0.jepsen_ledger; counting
        # them would report every acknowledged one as lost.
        self.assertEqual(findings, [])
        self.assertEqual([row["acknowledged_tokens"] for row in results["checkpoints"]], [1, 1, 1])
        self.assertEqual(results["families"], {"selected": ["smoke", "props", "keyed"], "totals": {
            "keyed": {"ok_reads": 3, "ok_writes": 3}, "props": {"ok_reads": 3, "ok_writes": 3},
            "smoke": {"ok_reads": 3, "ok_writes": 3}}})
        self.assertEqual(results["generations"][1]["families"]["keyed"], {"ok_reads": 1, "ok_writes": 1})
        self.assertIn(f"[[:append {KEYED + 1} 7] [:r {KEYED + 1} [7]]]", (root / "gen-001.edn").read_text())

    def test_selected_family_without_a_write_after_a_crash_is_incomplete(self):
        results, findings, _ = self.analyze(family_run(keyed_write_after_crash=False))
        self.assertEqual(jc.verdict_of(findings), jc.INCOMPLETE)
        self.assertEqual(results["missing_obligations"], [
            "after crash of generation 1: generation 2 has no successful keyed transaction with a write",
            "before checkpoint of generation 2: generation 2 has no successful keyed transaction with a write"])
        self.assertEqual(results["families"]["totals"]["keyed"], {"ok_reads": 3, "ok_writes": 2})

    def test_unselected_family_is_not_an_obligation_and_unknown_one_is_invalid(self):
        run = family_run(keyed_write_after_crash=False)
        run.provenance["parameters"]["workloads"] = ["smoke", "props"]
        _, findings, _ = self.analyze(run)
        self.assertEqual(findings, [])
        run.provenance["parameters"]["workloads"] = ["smoke", "maps"]
        _, findings, _ = self.analyze(run)
        self.assertEqual(findings, [{"class": jc.INVALID, "message": "provenance names unknown row families ['maps']"}])

    def test_post_crash_generation_without_success_no_longer_passes(self):
        # Generation 0 alone had a successful transaction. The aggregate
        # minimum (one comparison, one Elle-checked generation) was met.
        run = Run()
        run.admit(0, "initial", None, None, {})
        run.client(0, 0, [["append", 1, 1], ["r", 1, None]], [["append", 1, 1], ["r", 1, [1]]])
        run.event(event="pause", generation=0, observed_state="T")
        run.event(event="resume", generation=0)
        run.probe(0, "resume")
        run.observe(0, "checkpoint", [1], [[1]])
        run.checkpoint(0, {"1": [1]})
        run.admit(1, "checkpoint", 0, {"1": [1]}, {"1": [1]})
        run.client(2, 1, [["append", 1, 2]], kind="info", error="transport")
        run.observe(1, "crash", [1], [[]])
        run.crash(1)
        run.admit(2, "crash", 0, {"1": [1]}, {"1": [1]})
        run.client(3, 2, [["append", 1, 3]], kind="info", error="transport")
        run.observe(2, "checkpoint", [1], [[]])
        run.checkpoint(2, {"1": [1]})
        run.admit(3, "checkpoint", 2, {"1": [1]}, {"1": [1]})
        results, findings, _ = self.analyze(run)
        self.assertTrue(results["checkpoints"])
        self.assertEqual(results["elle"][0]["verdict"], "true")
        self.assertEqual(jc.verdict_of(findings), jc.INCOMPLETE)
        self.assertFinding(findings, jc.INCOMPLETE,
                           "after crash of generation 1: generation 2 has no successful smoke transaction with a read")
        self.assertFinding(findings, jc.INCOMPLETE, "before crash of generation 1: generation 1 has no successful")
        self.assertFinding(findings, jc.INCOMPLETE, "generation 2: 1 client completions and no successful transaction")
        # Only the campaign's own observation makes generation 2 checkable.
        self.assertEqual(results["generations"][2], {"completions": 1, "ok": 0, "ok_reads": 0, "ok_writes": 0,
                                                     "families": {}})

    def test_barn_missing_reply_stays_unknown_in_its_generation(self):
        run = healthy_run()
        run.client(4, 1, [["append", 2, 9]], kind="info", error="transport")
        results, findings, root = self.analyze(run)
        self.assertEqual(findings, [])
        self.assertIn(":type :info :f :txn :value [[:append 2 9]]", (root / "gen-001.edn").read_text())

    def test_adapter_reply_missing_stays_pending_in_the_send_generation(self):
        run = healthy_run()
        op_id = run.client(4, 1, [["append", 2, 9]], kind="info", error="transport")
        run.history[-1] = op(4, "info", [["append", 2, 9]], None, "adapter-timeout", op_id)
        run.journal = [row for row in run.journal if not (row["id"] == op_id and row["event"] == "complete")]
        results, findings, root = self.analyze(run)
        self.assertEqual(results["reconciliation"]["pending"], 1)
        self.assertIn(":process 4 :type :info :f :txn :value [[:append 2 9]]", (root / "gen-001.edn").read_text())
        # The adapter hung past Jepsen's timeout: harness evidence, not a Barn failure.
        self.assertEqual(self.classes(findings), {(jc.INVALID, "1 client completions were info:adapter-timeout")})

    def test_late_reply_after_jepsen_gave_up_stays_unknown(self):
        run = healthy_run()
        op_id = run.client(4, 1, [["append", 2, 9], ["r", 2, None]], [["append", 2, 9], ["r", 2, [9]]])
        run.history[-1] = op(4, "info", [["append", 2, 9], ["r", 2, None]], None, "adapter-timeout", op_id)
        results, findings, root = self.analyze(run)
        self.assertEqual(results["reconciliation"]["late"], 1)
        self.assertIn(":process 4 :type :info :f :txn :value [[:append 2 9] [:r 2 nil]]",
                      (root / "gen-001.edn").read_text())
        self.assertFalse([f for f in findings if "contradicts" in f["message"]])

    def test_unsent_operation_is_excluded_and_a_sent_failure_is_a_contradiction(self):
        run = healthy_run()
        run.client(5, None, [["append", 3, 1]], kind="fail", error="no-live-generation")
        run.client(6, 1, [["append", 3, 2]], kind="info", error="adapter-io")
        run.history[-1]["generation"] = None
        run.journal = [row for row in run.journal if not (row["id"] == run.next_id and row["event"] != "request")]
        results, findings, _ = self.analyze(run)
        self.assertEqual((results["reconciliation"]["unsent"], results["split"]["unsent"]), (2, 2))
        self.assertEqual(self.classes(findings), {(jc.INVALID, "1 client completions were info:adapter-io")})
        run = healthy_run()
        op_id = run.client(5, None, [["append", 3, 1]], kind="fail", error="connect")
        run.journal.insert(-1, {"event": "send", "id": op_id, "generation": 1, "port": 9000, "code": "", "phase": {}})
        _, findings, _ = self.analyze(run)
        self.assertFinding(findings, jc.INVALID, "Jepsen recorded fail for an operation sent in generation 1")

    def test_mixed_generation_is_invalid_harness_evidence(self):
        run = healthy_run()
        op_id = run.client(4, 1, [["r", 1, None]], [["r", 1, [3]]])
        run.history[-1]["generation"] = 2
        _, findings, _ = self.analyze(run)
        self.assertEqual(jc.verdict_of(findings), jc.INVALID)
        self.assertFinding(findings, jc.INVALID,
                           f"operation {op_id}): Jepsen generation 2, adapter sent it in generation 1")

    def test_journal_disagreeing_with_an_ok_value_or_missing_is_invalid(self):
        run = healthy_run()
        run.journal[2]["value"] = [["append", 1, 1], ["r", 1, [99]]]
        _, findings, _ = self.analyze(run)
        self.assertFinding(findings, jc.INVALID, "journal recorded ok")
        run = healthy_run()
        run.journal = None
        root = self.directory(run)
        with self.elle():
            _, findings = jc.analyze(root, root, Path("elle.jar"), "java")
        self.assertFinding(findings, jc.INVALID, "no adapter journal.jsonl")

    def test_no_post_heal_progress_is_a_recovery_failure(self):
        run = healthy_run()
        next(row for row in run.lifecycle if row.get("reason") == "resume").update(
            ok=False, failed_attempts=["TimeoutError: timed out"])
        _, findings, _ = self.analyze(run)
        self.assertEqual(jc.verdict_of(findings), jc.RECOVERY)
        self.assertFinding(findings, jc.RECOVERY, "progress probe after resume of generation 0 did not succeed")
        run = healthy_run()
        run.lifecycle = [row for row in run.lifecycle if not (row.get("event") == "probe" and row["generation"] == 2
                                                              and row["reason"] == "launch")]
        _, findings, _ = self.analyze(run)
        self.assertFinding(findings, jc.INCOMPLETE, "missing progress probe after launch of generation 2")

    def test_zero_actual_fault_is_incomplete(self):
        run = healthy_run()
        next(row for row in run.lifecycle if row.get("event") == "crash")["result"]["exit_code"] = 0
        _, findings, _ = self.analyze(run)
        self.assertFinding(findings, jc.INCOMPLETE, "crash of generation 1: SIGKILL was not observed")
        run = healthy_run()
        next(row for row in run.lifecycle if row.get("event") == "pause")["observed_state"] = "S"
        _, findings, _ = self.analyze(run)
        self.assertFinding(findings, jc.INCOMPLETE, "pause of generation 0: owned PID was not observed stopped")
        run = healthy_run()
        run.lifecycle = [row for row in run.lifecycle if row.get("event") != "pause"]
        _, findings, _ = self.analyze(run)
        self.assertFinding(findings, jc.INCOMPLETE, "scenario: zero pause faults were applied")

    def test_missing_final_observation_is_incomplete(self):
        run = healthy_run()
        run.lifecycle = [row for row in run.lifecycle if not (row.get("event") == "observation"
                                                              and row["reason"] == "crash")]
        _, findings, _ = self.analyze(run)
        self.assertEqual(jc.verdict_of(findings), jc.INCOMPLETE)
        self.assertFinding(findings, jc.INCOMPLETE, "missing final observation before crash of generation 1")
        run = healthy_run()
        next(row for row in run.lifecycle if row.get("event") == "observation").update(
            ok=False, failed_attempts=["TimeoutError: timed out"])
        _, findings, _ = self.analyze(run)
        self.assertFinding(findings, jc.RECOVERY, "final observation before checkpoint of generation 0")

    def test_scenario_must_reach_its_final_checkpoint_from_the_expected_pair(self):
        run = healthy_run()
        run.lifecycle = run.lifecycle[:run.lifecycle.index(next(r for r in run.lifecycle
                                                                if r.get("event") == "resume"
                                                                and r["generation"] == 2))]
        _, findings, _ = self.analyze(run)
        self.assertFinding(findings, jc.INCOMPLETE, "scenario: ended after crash of generation 1")
        run = healthy_run()
        next(r for r in run.lifecycle if r.get("event") == "admit" and r["generation"] == 2)["baseline_generation"] = 1
        _, findings, _ = self.analyze(run)
        self.assertFinding(findings, jc.INCOMPLETE,
                           "crash of generation 1: generation 2 was not admitted from checkpointed generation 0")

    def test_runtime_log_records_are_classified_with_their_raw_record(self):
        cases = [({"level": "ERROR", "msg": "panic in task", "go_stack": "x"}, jc.CORRECTNESS, "panic"),
                 ({"level": "ERROR", "msg": "PANIC: out of memory"}, jc.CORRECTNESS, "panic"),
                 ({"level": "ERROR", "msg": "checkpoint failed", "err": "disk"}, jc.RECOVERY, "checkpoint failure"),
                 ({"level": "WARN", "msg": "failed to restore queued task", "task_id": 3}, jc.RECOVERY,
                  "task restore failure"),
                 ({"level": "ERROR", "msg": "uncaught exception", "handled": False}, jc.INCOMPLETE,
                  "unexamined ERROR record")]
        for record, kind, label in cases:
            with self.subTest(record=record):
                run = healthy_run()
                run.logs[1].append(record)
                _, findings, _ = self.analyze(run)
                self.assertEqual([(f["class"], f["message"]) for f in findings],
                                 [(kind, f"generation 1 logs/latest.jsonl:3: {label}: {json.dumps(record)}")])
        run = healthy_run()
        run.server_logs[2] += "panic: runtime error: index out of range\n\ngoroutine 1 [running]:\n"
        run.logs[3] = None
        _, findings, _ = self.analyze(run)
        self.assertEqual(self.classes(findings), {
            (jc.CORRECTNESS, "generation 2 server.log:2: Go runtime crash: panic: runtime error: index out of range"),
            (jc.INCOMPLETE, "generation 3: runtime log logs/latest.jsonl is missing")})

    def test_elle_rejection_is_a_violation_and_undecided_is_incomplete(self):
        _, findings, _ = self.analyze(healthy_run(), verdict="false", code=1)
        self.assertEqual(jc.verdict_of(findings), jc.CORRECTNESS)
        self.assertFinding(findings, jc.CORRECTNESS, "generation 0: Elle rejected the history (exit 1)")
        _, findings, _ = self.analyze(healthy_run(), verdict="unknown", code=0)
        self.assertFinding(findings, jc.INCOMPLETE, "generation 0: Elle could not decide")

    def test_durability_violation_native_errors_and_lifecycle_failures_are_classified(self):
        run = healthy_run()
        run.lifecycle[-2]["recovered"] = {"1": [1, 2]}  # acknowledged token 4 lost at the checkpoint
        run.client(4, 2, [["append", 2, 9]], kind="info", error="native-error")
        run.event(event="failure", operation="crash", error="crash: RuntimeError: boom")
        run.event(event="failure", operation="jepsen", error="jepsen: RuntimeError: exited 1")
        _, findings, _ = self.analyze(run)
        self.assertTrue({(jc.CORRECTNESS, "generation 3 (checkpoint): key 1: checkpointed prefix [1, 2, 4] not "
                                          "preserved; recovered [1, 2]"),
                         (jc.INCOMPLETE, "1 client completions were info:native-error"),
                         (jc.RECOVERY, "crash: RuntimeError: boom"),
                         (jc.INVALID, "jepsen: RuntimeError: exited 1")} <= self.classes(findings))
        self.assertEqual(jc.verdict_of(findings), jc.CORRECTNESS)

    def test_missing_history_or_provenance(self):
        run = healthy_run()
        run.history, run.provenance = None, None
        _, findings, _ = self.analyze(run)
        self.assertEqual(self.classes(findings), {
            (jc.INVALID, "no provenance.json: the campaign's inputs are not recorded"),
            (jc.INCOMPLETE, "Jepsen wrote no history.jsonl")})


def pair(name, sidecar=None):
    """A synthetic database/sidecar digest pair."""
    return {"database": name.ljust(64, "d"), "waif_identities": (sidecar or name).ljust(64, "w")}


def evidence(digests):
    """Published-pair evidence rows (stable_file_digest shape) for a digest pair."""
    return {"database": {"sha256": digests["database"]},
            "waif_identities": {"sha256": digests["waif_identities"]}}


S0, A, F = pair("s0"), pair("a"), pair("f")


class Recovery:
    """Lifecycle and journal of one generation 0 that completes live checkpoint A
    (request at t=100, acknowledged at t=200), then is stopped during checkpoint F
    (request at t=300) and recovered as generation 1."""

    def __init__(self, stage="journal-published", journal=(F, A), output=A, temp=None):
        self.journal, self.lifecycle, self.next_id = [], [], 0
        self.artifacts = {"stage": stage, "output": output, "temp": temp, "recovery_directories": {},
                          "journal": None if journal is None else {"next": journal[0], "previous": journal[1]}}
        self.completed = A
        self.start_epoch, self.start_tasks = -1, 0

    def txn(self, value, send, complete=None, kind="ok", result=None, error=None):
        self.next_id += 1
        op_id = self.next_id
        self.journal.append({"event": "request", "id": op_id, "value": value})
        self.journal.append({"event": "send", "id": op_id, "generation": 0, "monotonic_ns": send})
        if kind is not None:
            done = {"event": "complete", "id": op_id, "type": kind, "monotonic_ns": complete,
                    "value": result if result is not None else value}
            if error:
                done["error"] = {"kind": error}
            self.journal.append(done)
        return op_id

    def build(self, recovered, epoch=0, tasks=0, rows=None, keys=(1,)):
        keys = list(keys)
        life = [{"event": "recovery-observation", "generation": 0, "observed_generation": None, "keys": [],
                 "ok": True, "epoch": self.start_epoch, "tasks": self.start_tasks, "rows": None},
                {"event": "admit", "generation": 0, "kind": "initial", "server": {"input_pair": S0}}]
        if self.completed is not None:
            life += [{"event": "checkpoint-request", "generation": 0, "seq": 1, "purpose": "live",
                      "boundary": {"signal_ns": 100}},
                     {"event": "checkpoint-complete", "generation": 0, "seq": 1, "observed_ns": 200,
                      "status": "complete", "outputs": evidence(self.completed)}]
        life += [{"event": "checkpoint-request", "generation": 0, "seq": 2, "purpose": "crash",
                  "boundary": {"signal_ns": 300}},
                 {"event": "checkpoint-stop", "generation": 0, "seq": 2, "observed_state": "T",
                  "artifacts": self.artifacts},
                 {"event": "checkpoint-crash", "generation": 0, "seq": 2, "result": {"exit_code": -9},
                  "forensic": [{"copy": "x"}], "restart": {"seq": 2}},
                 {"event": "recovery-observation", "generation": 1, "observed_generation": 0, "keys": keys,
                  "ok": True, "epoch": epoch, "tasks": tasks,
                  "rows": None if rows is None else [rows.get(key, []) for key in keys]},
                 {"event": "admit", "generation": 1, "kind": "checkpoint-crash", "restart": {"seq": 2},
                  "server": {"recovered_pair": evidence(recovered)}}]
        self.lifecycle = life
        return jc.snapshot_checks(life, self.journal)


class SnapshotOracleTests(unittest.TestCase):
    """Plan section 2 analyzer fixtures; each names the rule it exercises."""

    def lawful(self):
        case = Recovery()
        case.txn([["append", 1, 1]], send=10, complete=50)    # before A's request: in A and F
        case.txn([["append", 1, 2]], send=250, complete=260)  # after A's acknowledgment: never in A
        return case

    def assertClean(self, result):
        rows, findings = result
        self.assertEqual(findings, [])
        return rows[0]

    def messages(self, result, kind):
        return [message for found, message in result[1] if found == kind]

    def test_lawful_rollback_to_the_completed_checkpoint_loses_a_later_acknowledged_write(self):
        row = self.assertClean(self.lawful().build(A, rows={1: [1]}))
        self.assertEqual((row["selected_cut"], row["expected"], row["candidate_cuts"]),
                         ("completed checkpoint 1", A, ["completed checkpoint 1"]))

    def test_lost_checkpointed_update_is_rejected(self):
        found = self.messages(self.lawful().build(A, rows={1: []}), jc.CORRECTNESS)
        self.assertEqual(found, ["checkpoint-crash of generation 0: no permitted cut fits; as completed checkpoint 1: "
                                 "operation 1 completed before the checkpoint request; its writes [(1, 1)] are missing"])

    def test_post_capture_mutation_is_rejected_from_A_and_allowed_in_F(self):
        found = self.messages(self.lawful().build(A, rows={1: [1, 2]}), jc.CORRECTNESS)
        self.assertEqual(found, ["checkpoint-crash of generation 0: no permitted cut fits; as completed checkpoint 1: "
                                 "operation 2 was first sent after the checkpoint completed; its writes [(1, 2)] "
                                 "are present"])
        case = self.lawful()
        case.artifacts["stage"] = "both-renamed"
        case.artifacts["output"] = F
        row = self.assertClean(case.build(F, rows={1: [1, 2]}))
        self.assertEqual(row["selected_cut"], "pending checkpoint 2")

    def test_unacknowledged_valid_next_checkpoint_is_accepted(self):
        case = self.lawful()
        case.txn([["append", 1, 3]], send=350, complete=None, kind=None)  # in flight at the stop
        case.artifacts.update(stage="both-renamed", output=F)
        row = self.assertClean(case.build(F, rows={1: [1, 2, 3]}))
        self.assertEqual((row["stage"], row["selected_cut"]), ("both-renamed", "pending checkpoint 2"))
        row = self.assertClean(case.build(F, rows={1: [1, 2]}))  # the in-flight write may be absent too
        self.assertEqual(row["selected_cut"], "pending checkpoint 2")

    def test_partial_unknown_transaction_is_rejected_but_a_native_error_may_be_partial(self):
        case = self.lawful()
        case.txn([["append", 1, 3], ["append", 2, 9]], send=280, complete=290, kind="info", error="transport")
        case.artifacts.update(stage="both-renamed", output=F)
        found = self.messages(case.build(F, rows={1: [1, 2, 3], 2: []}, keys=(1, 2)), jc.CORRECTNESS)
        self.assertEqual(found, ["checkpoint-crash of generation 0: operation 3 (info): recovered [(1, 3)] of its "
                                 "writes [(1, 3), (2, 9)], not all or none"])
        self.assertClean(case.build(F, rows={1: [1, 2, 3], 2: [9]}, keys=(1, 2)))
        self.assertClean(case.build(F, rows={1: [1, 2], 2: []}, keys=(1, 2)))
        case.journal[-1]["error"] = {"kind": "native-error"}
        self.assertClean(case.build(F, rows={1: [1, 2, 3], 2: []}, keys=(1, 2)))

    def logged(self, rows, stopped_ns):
        case = self.lawful()
        case.build(A, rows=rows)
        stop = next(row for row in case.lifecycle if row["event"] == "checkpoint-stop")
        stop.update(commit_log=True, stopped_ns=stopped_ns)
        return jc.snapshot_checks(case.lifecycle, case.journal)

    def test_the_commit_log_may_lose_only_what_just_completed(self):
        # Operation 2 completed at 260, after the last checkpoint.
        row = self.assertClean(self.logged({1: [1, 2]}, 260 + 2 * jc.COMMIT_LOG_LOSS_NS))
        self.assertEqual((row["selected_cut"], row["lost_ms"]), ("commit log", 0))
        row = self.assertClean(self.logged({1: [1]}, 260 + 5_000_000))
        self.assertEqual((row["selected_cut"], row["lost_ms"]), ("commit log", 5))
        found = self.messages(self.logged({1: [1]}, 261 + jc.COMMIT_LOG_LOSS_NS), jc.CORRECTNESS)
        self.assertEqual(found, ["checkpoint-crash of generation 0: no permitted cut fits; as commit log: "
                                 "operation 2 completed before the checkpoint request; its writes [(1, 2)] "
                                 "are missing"])

    def test_mixed_snapshot_cut_fits_neither_checkpoint(self):
        case = self.lawful()
        case.txn([["append", 2, 5]], send=210, complete=220)  # between A's acknowledgment and F's request
        case.artifacts.update(stage="both-renamed", output=F)
        result = case.build(F, rows={1: [1, 2], 2: []}, keys=(1, 2))
        self.assertEqual(self.messages(result, jc.CORRECTNESS),
                         ["checkpoint-crash of generation 0: no permitted cut fits; as pending checkpoint 2: "
                          "operation 3 completed before the checkpoint request; its writes [(2, 5)] are missing"])

    def test_indistinguishable_pairs_accept_whichever_cut_the_rows_satisfy(self):
        for rows, selected in (({1: [1]}, "completed checkpoint 1"), ({1: [1, 2]}, "pending checkpoint 2")):
            with self.subTest(rows=rows):
                case = self.lawful()
                case.artifacts.update(stage="both-renamed", output=A, journal={"next": A, "previous": A})
                row = self.assertClean(case.build(A, rows=rows))
                self.assertEqual((row["candidate_cuts"], row["selected_cut"]),
                                 (["completed checkpoint 1", "pending checkpoint 2"], selected))

    def test_equal_portable_dump_with_different_waif_identity_is_not_the_other_cut(self):
        f_same_dump = pair("a", sidecar="other identities")
        case = self.lawful()
        case.artifacts.update(stage="journal-published", journal={"next": f_same_dump, "previous": A})
        row = self.assertClean(case.build(A, rows={1: [1]}))
        self.assertEqual(row["candidate_cuts"], ["completed checkpoint 1"])
        found = self.messages(case.build(A, rows={1: [1, 2]}), jc.CORRECTNESS)
        self.assertTrue(found and "as completed checkpoint 1" in found[0])  # F's rows on A's identities

    def test_duplicate_recovered_token_is_rejected(self):
        found = self.messages(self.lawful().build(A, rows={1: [1, 1]}), jc.CORRECTNESS)
        self.assertIn("checkpoint-crash of generation 0: key 1: recovered row [1, 1] repeats a token", found)

    def test_never_sent_token_is_rejected(self):
        found = self.messages(self.lawful().build(A, rows={1: [1, 77]}), jc.CORRECTNESS)
        self.assertIn("checkpoint-crash of generation 0: key 1: recovered token 77 was never sent in this generation",
                      found)

    def test_mixed_pair_is_recognised_as_no_permitted_cut_and_breaks_the_publication_contract(self):
        mixed = {"database": F["database"], "waif_identities": A["waif_identities"]}
        result = self.lawful().build(mixed, rows={1: [1]})
        self.assertEqual(sorted(self.messages(result, jc.RECOVERY)), sorted([
            f"checkpoint-crash of generation 0: recovery selected {mixed}; frozen stage journal-published "
            f"requires {A}",
            f"checkpoint-crash of generation 0: recovered pair {mixed} matches no permitted cut "
            f"(['unchanged input', 'completed checkpoint 1', 'pending checkpoint 2'])"]))

    def test_recovery_must_follow_the_frozen_stage(self):
        case = self.lawful()  # journal published, previous A present: recovery must restore A
        result = case.build(F, rows={1: [1, 2]})
        self.assertEqual(self.messages(result, jc.RECOVERY),
                         [f"checkpoint-crash of generation 0: recovery selected {F}; frozen stage "
                          f"journal-published requires {A}"])

    def test_no_output_recovers_the_unchanged_input_with_empty_rows(self):
        case = Recovery(stage="staging", journal=None, output=None)
        case.completed = None
        case.txn([["append", 1, 1]], send=310, complete=320)
        row = self.assertClean(case.build(S0, epoch=-1, rows=None))
        self.assertEqual(row["selected_cut"], "unchanged input")
        found = self.messages(case.build(S0, epoch=0, rows={1: [1]}), jc.CORRECTNESS)
        self.assertIn("checkpoint-crash of generation 0: no permitted cut fits; as unchanged input: the input "
                      "generation 0 started from had epoch marker -1, recovered marker is 0", found)

    def test_a_checkpoint_cut_needs_the_crashed_generation_admitted(self):
        found = self.messages(self.lawful().build(A, epoch=-1, rows=None), jc.CORRECTNESS)
        self.assertEqual(found, ["checkpoint-crash of generation 0: no permitted cut fits; as completed checkpoint "
                                 "1: completed checkpoint 1 was captured after generation 0 was admitted, but the "
                                 "recovered epoch marker is -1"])

    def test_included_transaction_needs_what_it_read(self):
        case = self.lawful()
        case.txn([["append", 2, 7], ["r", 1, None]], send=60, complete=70,
                 result=[["append", 2, 7], ["r", 1, [1, 2]]])  # read token 2 before A's request
        found = self.messages(case.build(A, rows={1: [1], 2: [7]}, keys=(1, 2)), jc.CORRECTNESS)
        self.assertIn("checkpoint-crash of generation 0: operation 3: its writes were recovered but tokens [2] it "
                      "read on key 1 were not", found)

    def test_reads_must_be_prefix_comparable_with_the_recovered_rows(self):
        case = self.lawful()
        case.txn([["r", 1, None]], send=60, complete=70, result=[["r", 1, [2]]])
        found = self.messages(case.build(A, rows={1: [1]}), jc.CORRECTNESS)
        self.assertIn("checkpoint-crash of generation 0: operation 3: read [2] on key 1 is not prefix-comparable "
                      "with recovered [1]", found)

    def test_a_restored_task_makes_the_observation_untrustworthy(self):
        result = self.lawful().build(A, tasks=1, rows={1: [1]})
        self.assertEqual(self.messages(result, jc.INCOMPLETE),
                         ["checkpoint-crash of generation 0: 1 queued tasks recovered outside the task lane, 0 at "
                          "the generation's own launch; a restored task could have changed the observed rows"])

    def test_recovered_rows_join_the_crashed_generation_elle_history(self):
        case = self.lawful()
        case.build(A, rows={1: [1]})
        ops = jc.observation_ops(case.lifecycle, 0)
        self.assertEqual(ops, [{"process": jc.RECOVERY_PROCESS, "type": "invoke", "f": "txn",
                                "value": [["r", 1, None]]},
                               {"process": jc.RECOVERY_PROCESS, "type": "ok", "f": "txn",
                                "value": [["r", 1, [1]]]}])
        case.build(S0, epoch=-1, rows=None)
        self.assertEqual(jc.observation_ops(case.lifecycle, 0), [])

    def test_checkpoint_crash_obligations(self):
        case = self.lawful()
        case.build(A, rows={1: [1]})
        lifecycle = case.lifecycle

        def live_only(missing):
            # This fixture has no pause/crash/graceful checkpoint or probes; keep the live-lane findings.
            return [(kind, m) for kind, m in missing
                    if ("checkpoint-crash" in m or "live checkpoint" in m) and not m.startswith("scenario:")]

        _, missing = jc.obligations({}, lifecycle, families=(), live=True)
        missing = live_only(missing)
        self.assertEqual([m for _, m in missing], ["missing final observation before checkpoint-crash of generation 0"])
        broken = copy.deepcopy(lifecycle)
        for row in broken:
            if row["event"] == "checkpoint-stop":
                row["observed_state"] = "S"
            if row["event"] == "checkpoint-crash":
                row.update(forensic=[], result={"exit_code": 0})
            if row["event"] == "recovery-observation" and row["generation"] == 1:
                row.update(ok=False, failed_attempts=["TimeoutError"], deadline_seconds=30.0)
        broken = [row for row in broken if row["event"] != "checkpoint-complete"]
        _, missing = jc.obligations({}, broken, families=(), live=True)
        missing = live_only(missing)
        self.assertEqual({m for _, m in missing}, {
            "missing final observation before checkpoint-crash of generation 0",
            "checkpoint-crash of generation 0: owned PID was not observed stopped before the kill",
            "checkpoint-crash of generation 0: SIGKILL was not observed on the owned PID (exit code 0)",
            "checkpoint-crash of generation 0: no forensic copy of the artifacts was preserved",
            "recovery observation of checkpoint-crash of generation 0 did not succeed within 30.0s: ['TimeoutError']",
            "live checkpoint 1 of generation 0: no completion with a published pair digest"})
        self.assertIn((jc.INCOMPLETE, "scenario: zero completed live checkpoints"),
                      jc.obligations({}, broken, families=(), live=True)[1])
        self.assertNotIn((jc.INCOMPLETE, "scenario: zero completed live checkpoints"),
                         jc.obligations({}, broken, families=(), live=False)[1])
        self.assertIn((jc.RECOVERY, "recovery observation of checkpoint-crash of generation 0 did not succeed "
                                    "within 30.0s: ['TimeoutError']"), missing)


class ProvenanceTests(unittest.TestCase):
    def test_records_every_input_hash_and_all_parameters(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            for name in ("barn", "elle.jar", "jepsen.jar", "Test.db"):
                (root / name).write_bytes(name.encode())
            args = SimpleNamespace(db=root / "Test.db", barn=root / "barn", elle_jar=root / "elle.jar",
                                   jepsen_jar=root / "jepsen.jar", java=str(root / "no-java"), phase1=1, phase3=2,
                                   phase_live=7, rate=3, concurrency=4, seed=5, jepsen_timeout=6,
                                   workloads=["smoke", "keyed"], stages=["staged-2"], stage_seconds=8,
                                   control=None, tasks=True, dwell=9, phase_transport=10,
                                   transport_kinds=["pre-send", "pause"], leak_check=True)
            row = jc.provenance(args, root)
        sha = jc.barn_process.bench.sha256_file
        self.assertEqual(row["parameters"], {"phase1": 1, "phase3": 2, "phase_live": 7, "rate": 3, "concurrency": 4,
                                             "seed": 5, "jepsen_timeout": 6, "workloads": ["smoke", "keyed"],
                                             "stages": ["staged-2"], "stage_seconds": 8, "control": None,
                                             "tasks": True, "dwell": 9, "phase_transport": 10,
                                          "transport_kinds": ["pre-send", "pause"], "leak_check": True})
        self.assertEqual((row["transport_lane"]["recovery_bound_seconds"],
                          row["transport_lane"]["recovery_bound_derivation"]),
                         (jc.RECOVERY_BOUND, jc.RECOVERY_BOUND_DERIVATION))
        self.assertEqual(row["task_lane"]["hold_seconds"], jc.HOLD_SECONDS)
        self.assertEqual(row["stage_schedule"], {"staged-2": jc.STAGE_SCHEDULE["staged-2"]})
        self.assertEqual(row["live_checkpoints"], {"deadline_seconds": jc.CHECKPOINT_DEADLINE,
                                                   "delay_span": jc.DELAY_SPAN,
                                                   "first_delay_seconds": jc.FIRST_DELAY_SECONDS})
        self.assertEqual(row["families"], {"smoke": jc.FAMILIES["smoke"], "keyed": jc.FAMILIES["keyed"]})
        self.assertEqual((row["barn"]["size_bytes"], row["checker_jar"]["size_bytes"],
                          row["jepsen"]["jar"]["size_bytes"], row["fixture"]["database"]["size_bytes"]),
                         (4, 8, 10, 7))
        self.assertEqual(row["fixture"]["waif_identities"]["sha256"], None)
        self.assertEqual(row["config"]["sha256"], sha(jc.CONFIG))
        self.assertTrue(row["java"].startswith("unavailable:"))
        self.assertTrue(row["fixture"]["conformance_revision"].startswith("unavailable:"))
        self.assertEqual(len(row["source_tree"]["tree"]), 40)
        for key in ("uname", "filesystem", "cpu_count", "cpu_affinity", "environment", "os_release"):
            self.assertIn(key, row["runner"])


class MainTests(unittest.TestCase):
    def setUp(self):
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        self.root = Path(temporary.name)
        self.jar = self.root / "elle.jar"
        self.jar.write_bytes(b"jar")

    def main(self, archive, name):
        def run(command, log):
            Path(command[-1]).exists() or self.fail("Elle input was not written")
            return 0, f"{command[-1]} true\n"
        with patch.object(jc.check_elle, "run", side_effect=run), \
             contextlib.redirect_stdout(io.StringIO()), contextlib.redirect_stderr(io.StringIO()):
            code = jc.main(["--analyze", str(archive), "--output", str(self.root / name),
                            "--elle-jar", str(self.jar)])
        return code, self.root / name

    def test_workloads_name_distinct_known_families(self):
        common = ["--output", str(self.root / "out"), "--elle-jar", str(self.jar), "--barn", "b", "--db", "d",
                  "--jepsen-jar", "j"]
        for workloads in ("smoke,maps", "props,props", ""):
            with self.subTest(workloads=workloads), contextlib.redirect_stderr(io.StringIO()):
                with self.assertRaises(SystemExit):
                    jc.main(common + ["--workloads", workloads])
        seen = []
        with patch.object(jc, "run_campaign", side_effect=lambda args, output: seen.append(args.workloads)), \
             patch.object(jc, "analyze", return_value=({}, [])), contextlib.redirect_stdout(io.StringIO()):
            self.assertEqual(jc.main(common + ["--workloads", "smoke,props,keyed"]), 0)
        self.assertEqual(seen, [["smoke", "props", "keyed"]])

    def test_analyze_replay_of_an_archived_result_is_exact(self):
        archive = healthy_run().write(self.root / "archive")
        replays = [self.main(archive, name) for name in ("first", "second")]
        self.assertEqual([code for code, _ in replays], [0, 0])
        texts = []
        for _, directory in replays:
            results = json.loads((directory / "results.json").read_text())
            self.assertEqual((results["verdict"], results["classes"], results["findings"]), ("healthy", [], []))
            for key in ("argv", "analyze_command"):
                results.pop(key)
            texts.append(json.dumps(results, sort_keys=True).replace(json.dumps(str(directory))[1:-1], "<OUT>"))
        self.assertEqual(texts[0], texts[1])
        for name in ("gen-000.edn", "gen-001.edn", "gen-002.edn"):
            self.assertEqual((replays[0][1] / name).read_bytes(), (replays[1][1] / name).read_bytes())
        self.assertEqual(json.loads((replays[0][1] / "results.json").read_text())["provenance"],
                         {"fixture": "synthetic"})

    def test_exit_status_names_the_most_severe_class(self):
        cases = {"healthy": (healthy_run(), 0)}
        run = healthy_run()
        next(row for row in run.lifecycle if row.get("reason") == "resume")["ok"] = False
        cases["recovery"] = (run, 3)
        run = healthy_run()
        run.lifecycle = [row for row in run.lifecycle if row.get("event") != "pause"]
        cases["incomplete"] = (run, 4)
        run = healthy_run()
        run.history[1]["generation"] = 1
        cases["invalid"] = (run, 5)
        run = copy.deepcopy(cases["recovery"][0])
        run.lifecycle[-2]["recovered"] = {"1": []}
        cases["correctness"] = (run, 1)
        for name, (run, expected) in cases.items():
            with self.subTest(name=name):
                code, directory = self.main(run.write(self.root / f"archive-{name}"), name)
                self.assertEqual(code, expected)
                results = json.loads((directory / "results.json").read_text())
                self.assertEqual(jc.EXIT_CODES[results["verdict"]], expected)

    def test_missing_lifecycle_is_invalid_harness_evidence(self):
        (self.root / "empty").mkdir()
        code, directory = self.main(self.root / "empty", "out")
        self.assertEqual(code, 5)
        self.assertIn("lifecycle.jsonl", json.loads((directory / "results.json").read_text())["findings"][0]["message"])


class FakeServer:
    def __init__(self, executable, db, run_dir, port, log, recovered_input=None):
        self.db, self.run_dir, self.port, self.log = db, run_dir, port, log
        self.paused, self.identity, self.proc = False, {"db": str(db)}, SimpleNamespace(poll=lambda: None)
        self.verified = True
        self.recovered_input = recovered_input

    def start(self):
        self.log.append(("start", self.db.name, self.db.read_bytes(), self.port))

    def pause(self):
        self.paused = True
        return "T"

    def resume(self):
        self.log.append(("resume", self.port))
        self.paused = False

    def crash(self):
        self.log.append(("crash", self.port))
        self.proc = SimpleNamespace(poll=lambda: -9)
        return {"exit_code": -9, "forced": True}

    def stop(self):
        self.log.append(("stop", self.port))
        self.proc = SimpleNamespace(poll=lambda: 0)
        if not self.verified:
            return {"exit_code": 0, "final_checkpoint": {"verified": False, "reason": "bad pair"}}
        database, sidecar = Path(str(self.db) + ".new"), Path(str(self.db) + ".new.waifids")
        database.write_bytes(b"checkpoint of " + self.db.read_bytes())
        sidecar.write_bytes(b"sidecar")
        return {"exit_code": 0, "final_checkpoint": {"verified": True, "outputs": {
            "database": {"path": str(database), "sha256": jc.barn_process.bench.sha256_file(database)},
            "waif_identities": {"path": str(sidecar), "sha256": jc.barn_process.bench.sha256_file(sidecar)}}}}


class CampaignTests(unittest.TestCase):
    server_type = FakeServer

    def campaign(self, probe_fails=False, **options):
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        root = Path(temporary.name)
        (root / "Test.db").write_bytes(b"fixture")
        log, servers, ports = [], [], iter(range(9000, 9100))
        ledger = {9000: {}}
        def evaluate(port, code):
            if servers and servers[-1].paused and code.startswith("#0.jepsen_probe = "):
                return socket.timeout("timed out")  # a SIGSTOPped server never replies
            if code == jc.ADMIT_CODE:
                return ok(ledger.get(port, {1: [1]}))
            if code == jc.ROWS_CODE:
                return ok([port % 100 + n for n in range(7)])
            if code.startswith("#0.jepsen_probe = "):
                return ConnectionRefusedError("refused") if probe_fails else ok(int(code.split()[2][:-1]))
            if code == jc.PROBE_READ_CODE:
                return ok(1)
            if code.startswith("rows = #0.jepsen_rows; led = #0.jepsen_ledger; out = {}; out = "):
                return ok([[7]] * code.count("maphaskey"))
            if code.startswith('e = ("jepsen_epoch"'):
                return ok(recovery(port, code))
            if "#0.jepsen_epoch = " in code:
                return ok(int(code.split("#0.jepsen_epoch = ")[1].split(";")[0]))
            return ok({1: [1]})
        def recovery(port, code):
            """The pre-admission read: by default no marker, no tasks, no rows."""
            return recoveries.get(port, [-1, 0, []])
        recoveries = {}
        self.recoveries = recoveries
        script = {"execute": evaluate}
        self.script_codes = lambda: script.get("codes", [])
        def server_class(*args, **kwargs):
            servers.append(self.server_type(*args, log, **kwargs))
            return servers[-1]
        output = root / "run"
        output.mkdir()
        campaign = jc.Campaign(root / "barn", root / "Test.db", output,
                               lambda port: FakeTransport(port, script), server_class=server_class,
                               port_source=lambda: next(ports), probe_deadline=0, **options)
        return campaign, log, servers, output

    def test_generations_launch_from_the_fixture_then_the_latest_verified_pair(self):
        campaign, log, servers, output = self.campaign()
        campaign.launch("initial")
        self.assertEqual(campaign.live, (0, 9000))
        servers[0].paused = True
        self.assertEqual(campaign.fault("checkpoint")["value"], {"checkpointed": 0, "generation": 1})
        self.assertEqual(log[1], ("resume", 9000))  # SIGTERM never goes to a frozen process
        self.assertEqual(campaign.fault("crash")["value"], {"crashed": 1, "generation": 2})
        starts = [entry for entry in log if entry[0] == "start"]
        self.assertEqual([entry[2] for entry in starts],
                         [b"fixture", b"checkpoint of fixture", b"checkpoint of fixture"])
        self.assertEqual((output / "gen-002" / "input.db.waifids").read_bytes(), b"sidecar")
        rows = jc.load_jsonl(output / "lifecycle.jsonl")
        admits = [row for row in rows if row["event"] == "admit"]
        self.assertEqual([(row["kind"], row["baseline_generation"], row["baseline"]) for row in admits],
                         [("initial", None, None), ("checkpoint", 0, {"1": [1]}), ("crash", 0, {"1": [1]})])
        self.assertEqual(admits[1]["recovered"], {"1": [1]})

    def test_every_launch_and_resume_is_probed_and_every_end_is_observed(self):
        campaign, log, servers, output = self.campaign()
        campaign.launch("initial")
        campaign.touch(0, [4, 2])
        campaign.fault("pause")
        campaign.fault("resume")
        campaign.fault("crash")
        rows = jc.load_jsonl(output / "lifecycle.jsonl")
        self.assertEqual([(row["event"], row.get("reason")) for row in rows],
                         [("recovery-observation", None), ("admit", None), ("probe", "launch"), ("pause", None),
                          ("resume", None), ("probe", "resume"), ("observation", "crash"), ("crash", None),
                          ("recovery-observation", None), ("admit", None), ("probe", "launch")])
        rows = rows[1:8] + rows[9:]
        self.assertEqual(rows[2]["observed_state"], "T")
        self.assertTrue(all(row["ok"] for row in rows if row["event"] == "probe"))
        self.assertEqual((rows[1]["value"], rows[4]["value"]), ({"written": 1, "read": 1}, {"written": 2, "read": 1}))
        self.assertEqual((rows[5]["keys"], rows[5]["ok"], rows[5]["value"]), ([2, 4], True, [[7], [7]]))
        journal = jc.load_jsonl(output / "journal.jsonl")
        self.assertEqual([(row["event"], row["f"], row["fault_seq"]) for row in journal],
                         [("fault-begin", "pause", 1), ("fault-end", "pause", 1), ("fault-begin", "resume", 2),
                          ("fault-end", "resume", 2), ("fault-begin", "crash", 3), ("fault-end", "crash", 3)])

    def test_failed_probe_is_recorded_without_stopping_the_campaign(self):
        campaign, _, _, output = self.campaign(probe_fails=True)
        campaign.launch("initial")
        probe = jc.load_jsonl(output / "lifecycle.jsonl")[2]
        self.assertEqual((probe["event"], probe["ok"], probe["failed_attempts"]),
                         ("probe", False, ["ConnectionRefusedError: refused"]))
        self.assertEqual(campaign.live, (0, 9000))

    def test_unverified_checkpoint_fails_the_campaign_without_relaunch(self):
        campaign, log, servers, _ = self.campaign()
        campaign.launch("initial")
        servers[0].verified = False
        reply = campaign.fault("checkpoint")
        self.assertEqual((reply["type"], reply["error"]["kind"]), ("info", "lifecycle"))
        self.assertIsNone(campaign.live)
        self.assertEqual(len(servers), 1)
        self.assertEqual(campaign.fault("pause")["error"]["kind"], "campaign-failed")
        self.assertIn("not verified", campaign.failures[0])

    def test_tampered_verified_pair_is_refused_before_launch(self):
        campaign, log, servers, _ = self.campaign()
        campaign.launch("initial")
        campaign.fault("checkpoint")
        Path(campaign.source["database"]).write_bytes(b"tampered")
        reply = campaign.fault("crash")
        self.assertEqual(reply["type"], "info")
        self.assertIn("does not match its verified source", campaign.failures[0])
        self.assertEqual(len(servers), 2)

    def test_finish_resumes_and_stops_only_a_live_owned_server(self):
        campaign, log, servers, _ = self.campaign()
        campaign.launch("initial")
        servers[0].paused = True
        campaign.finish()
        self.assertEqual(log[-2:], [("resume", 9000), ("stop", 9000)])
        campaign.finish()  # already exited: nothing is signalled
        self.assertEqual(log[-1], ("stop", 9000))


class FakeLiveServer(FakeServer):
    """FakeServer with SIGALRM checkpoints that write real publication files."""

    def __init__(self, *args, **kwargs):
        super().__init__(*args, **kwargs)
        self.fail_next = False

    def request_checkpoint(self):
        self.log.append(("sigalrm", self.port))
        Path(str(self.db) + ".tmp").write_bytes(b"staging")  # BeginCheckpoint's temp file
        return {"signal_ns": time.monotonic_ns(), "log_offset_bytes": 0, "outputs_before_signal": {}}

    def wait_checkpoint(self, boundary, timeout):
        self.log.append(("wait", self.port))
        if self.fail_next:
            return {"status": "failed", "started": 1, "complete": [], "failed": ["disk full"]}
        Path(str(self.db) + ".tmp").unlink()
        database, sidecar = Path(str(self.db) + ".new"), Path(str(self.db) + ".new.waifids")
        database.write_bytes(b"live checkpoint of " + self.db.read_bytes())
        sidecar.write_bytes(b"live sidecar")
        return {"status": "complete", "started": 1, "complete": [10], "failed": [], "duration_ms": 10,
                "observed_ns": time.monotonic_ns(), "outputs": {
                    "database": {"path": str(database), "sha256": jc.barn_process.bench.sha256_file(database)},
                    "waif_identities": {"path": str(sidecar), "sha256": jc.barn_process.bench.sha256_file(sidecar)}}}

    def checkpoint_log(self, boundary):
        return {"started": 1, "complete": [], "failed": []}


class LiveCampaignTests(CampaignTests):
    server_type = FakeLiveServer

    def test_checkpoint_crash_restarts_in_place_from_the_interrupted_output(self):
        campaign, log, servers, output = self.campaign()
        campaign.launch("initial")
        self.assertEqual(campaign.fault("live-checkpoint")["value"], {"checkpoint": 1, "generation": 0})
        self.assertEqual(campaign.fault("checkpoint-crash")["value"], {"crashed": 0, "generation": 1})
        first, second = servers
        self.assertEqual(second.db, Path(str(first.db) + ".new"))  # the actual output path, not a copy
        self.assertEqual(second.recovered_input["kind"], "interrupted-checkpoint-output")
        self.assertEqual(second.recovered_input["stage"], "staging")
        self.assertEqual([entry[0] for entry in log if entry[0] in ("sigalrm", "wait", "crash")],
                         ["sigalrm", "wait", "sigalrm", "crash"])  # one request at a time
        rows = jc.load_jsonl(output / "lifecycle.jsonl")
        self.assertEqual([row["event"] for row in rows][3:], [
            "checkpoint-request", "checkpoint-complete", "observation", "checkpoint-request", "checkpoint-stop",
            "checkpoint-crash", "recovery-observation", "admit", "probe"])
        stop = next(row for row in rows if row["event"] == "checkpoint-stop")
        self.assertEqual((stop["observed_state"], stop["artifacts"]["stage"]), ("T", "staging"))
        crash = next(row for row in rows if row["event"] == "checkpoint-crash")
        self.assertEqual({Path(item["copy"]).name for item in crash["forensic"]},
                         {"input.db", "input.db.new", "input.db.new.waifids", "input.db.tmp"})
        request = next(row for row in rows if row["event"] == "checkpoint-request" and row["purpose"] == "crash")
        self.assertLessEqual(request["delay_seconds"], request["delay_span_seconds"])
        self.assertEqual(request["delay_span_seconds"], jc.DELAY_SPAN * 0.01)
        recovery = next(row for row in rows if row["event"] == "recovery-observation" and row["generation"] == 1)
        self.assertEqual((recovery["observed_generation"], recovery["ok"]), (0, True))
        self.assertEqual(rows[-2]["restart"], second.recovered_input)

    def test_without_a_checkpoint_output_the_unchanged_input_is_copied(self):
        campaign, log, servers, output = self.campaign()
        campaign.launch("initial")
        campaign.fault("checkpoint-crash")
        first, second = servers
        self.assertEqual(second.recovered_input["kind"], "no-checkpoint-output")
        self.assertEqual(second.db, output / "gen-001" / "input.db")
        self.assertEqual(second.db.read_bytes(), first.db.read_bytes())
        request = next(row for row in jc.load_jsonl(output / "lifecycle.jsonl")
                       if row["event"] == "checkpoint-request")
        self.assertEqual(request["delay_span_seconds"], jc.DELAY_SPAN * jc.FIRST_DELAY_SECONDS)

    def test_failed_live_checkpoint_fails_the_campaign(self):
        campaign, log, servers, output = self.campaign()
        campaign.launch("initial")
        servers[0].fail_next = True
        reply = campaign.fault("live-checkpoint")
        self.assertEqual((reply["type"], reply["error"]["kind"]), ("info", "lifecycle"))
        self.assertIn("live checkpoint 1 of generation 0 failed", campaign.failures[0])
        self.assertEqual(jc.load_jsonl(output / "lifecycle.jsonl")[-2]["event"], "checkpoint-failed")

    def test_recovered_rows_are_read_before_admission_through_the_crashed_layout(self):
        campaign, log, servers, output = self.campaign()
        campaign.launch("initial")
        campaign.touch(0, [1, jc.FAMILIES["props"]["base"] + 2])
        self.recoveries[9001] = [0, 0, [[1], [5]]]
        campaign.fault("checkpoint-crash")
        codes = [code for port, code in self.script_codes() if port == 9001]
        self.assertTrue(codes[0].startswith('e = ("jepsen_epoch" in properties(#0)) ? #0.jepsen_epoch | -1; '
                                            't = length(queued_tasks()); if (e != 0) return {e, t, {}}; endif '))
        self.assertTrue(codes[0].endswith("return {e, t, out};"))
        # Generation 0's layout is objects 0..6; property key K lives on object K mod 4.
        self.assertIn(f"#2.jp{jc.FAMILIES['props']['base'] + 2}", codes[0])
        self.assertEqual(codes[1], jc.ADMIT_CODE)  # admission only after the observation
        recovery = next(row for row in jc.load_jsonl(output / "lifecycle.jsonl")
                        if row["event"] == "recovery-observation" and row["generation"] == 1)
        self.assertEqual((recovery["epoch"], recovery["rows"]), (0, [[1], [5]]))


class FakeStageServer(FakeLiveServer):
    """FakeLiveServer whose elle stop spec (environment) makes it stop itself."""

    def __init__(self, *args, environment=None, **kwargs):
        super().__init__(*args, **kwargs)
        self.environment = environment or {}
        self.unreachable = False

    def _stopped(self, requested):
        point, occurrence = requested.rsplit(":", 1)
        self.paused = True
        return {"record": {"msg": "checkpoint stop", "point": point, "occurrence": int(occurrence), "pid": 4242},
                "observed_state": "T", "owned_pid": 4242, "requested": requested}

    def wait_stop(self, boundary, requested, timeout):
        self.log.append(("wait-stop", requested, self.environment.get(jc.STOP_ENV)))
        if self.unreachable:
            raise TimeoutError(f"no checkpoint stop record for {requested}")
        return self._stopped(requested)

    def start_until_stop(self, requested, timeout):
        self.log.append(("start-until-stop", self.db.name, requested, self.environment.get(jc.STOP_ENV)))
        return self._stopped(requested)


class StageCampaignTests(CampaignTests):
    server_type = FakeStageServer

    def test_each_generation_is_armed_with_its_step_and_stops_there(self):
        campaign, log, servers, output = self.campaign(stages=["staged-2", "double-crash"])
        campaign.launch("initial")
        self.assertEqual(servers[0].environment, {jc.STOP_ENV: "checkpoint/staged:2"})
        self.assertEqual(campaign.fault("stage-crash")["value"], {"crashed": 0, "generation": 1})
        # Occurrence 2: one acknowledged live checkpoint, then the stopping request.
        self.assertEqual([entry[0] for entry in log if entry[0] in ("sigalrm", "wait", "wait-stop", "crash")],
                         ["sigalrm", "wait", "sigalrm", "wait-stop", "crash"])
        self.assertEqual(servers[1].environment, {jc.STOP_ENV: "checkpoint/database-renamed:2"})
        self.assertEqual(servers[1].db, Path(str(servers[0].db) + ".new"))
        self.assertEqual(campaign.fault("stage-crash")["value"], {"crashed": 1, "generation": 2})
        stopper, relaunched = servers[2], servers[3]
        self.assertEqual(stopper.environment, {jc.STOP_ENV: "checkpoint/recovery-database-restored:1"})
        self.assertEqual(stopper.db, relaunched.db)  # the same files are recovered again
        self.assertEqual(relaunched.environment, {})  # the schedule is used up
        self.assertIn(("start-until-stop", "input.db.new.new", "checkpoint/recovery-database-restored:1",
                       "checkpoint/recovery-database-restored:1"), log)
        rows = jc.load_jsonl(output / "lifecycle.jsonl")
        stops = [row for row in rows if row["event"] == "checkpoint-stop"]
        self.assertEqual([(row["stage"], row["record"]["point"], row["observed_state"]) for row in stops],
                         [("staged-2", "checkpoint/staged", "T"), ("double-crash", "checkpoint/database-renamed", "T")])
        second = next(row for row in rows if row["event"] == "recovery-stop")
        self.assertEqual((second["generation"], second["crashed_generation"], second["record"]["point"]),
                         (2, 1, "checkpoint/recovery-database-restored"))
        self.assertTrue(second["forensic"])
        self.assertTrue((output / "gen-002-recovery-forensic").is_dir())
        self.assertEqual([row.get("stage") for row in rows if row["event"] == "admit"],
                         ["staged-2", "double-crash", None])

    def test_an_unreached_stop_is_recorded_and_fails_the_campaign(self):
        campaign, log, servers, output = self.campaign(stages=["capture-1"])
        campaign.launch("initial")
        servers[0].unreachable = True
        reply = campaign.fault("stage-crash")
        self.assertEqual((reply["type"], reply["error"]["kind"]), ("info", "lifecycle"))
        row = next(row for row in jc.load_jsonl(output / "lifecycle.jsonl") if row["event"] == "stage-unreached")
        self.assertEqual((row["stage"], row["requested_stop"]), ("capture-1", "checkpoint/capture:1"))
        self.assertIn("no checkpoint stop record", row["error"])

    def test_stage_crash_needs_an_armed_step(self):
        campaign, log, servers, output = self.campaign()
        campaign.launch("initial")
        self.assertEqual(servers[0].environment, {})
        reply = campaign.fault("stage-crash")
        self.assertIn("has no armed stage step", reply["error"]["message"])

    def test_a_control_fault_reaches_every_process(self):
        campaign, log, servers, output = self.campaign(stages=["pair-renamed-1"], control="checkpoint-drop-append")
        campaign.launch("initial")
        campaign.fault("stage-crash")
        self.assertEqual(servers[0].environment, {jc.FAULT_ENV: "checkpoint-drop-append",
                                                  jc.STOP_ENV: "checkpoint/pair-renamed:1"})
        self.assertEqual(servers[1].environment, {jc.FAULT_ENV: "checkpoint-drop-append"})


def stage_run(step, *, seq=2, record=None, state="T", frozen=None, exit_code=-9, cuts=("completed checkpoint 1",),
              recovered=A, classes=(), witnesses=()):
    """Lifecycle rows and a snapshot_checks row for one stage crash."""
    spec = jc.STAGE_SCHEDULE[step]
    point, occurrence = spec["point"], spec["occurrence"]
    lifecycle = [{"event": "checkpoint-stop", "generation": 0, "seq": seq, "stage": step, "owned_pid": 4242,
                  "observed_state": state, "record": record or {"point": point, "occurrence": occurrence, "pid": 4242},
                  "artifacts": {"stage": frozen or spec["frozen"], "journal": None, "output": A}},
                 {"event": "checkpoint-crash", "generation": 0, "seq": seq, "result": {"exit_code": exit_code},
                  "restart": {"kind": "interrupted-checkpoint-output"}}]
    recovery = {"generation": 0, "seq": seq, "recovered": recovered, "candidate_cuts": list(cuts),
                "selected_cut": cuts[0] if cuts else None, "witnesses": list(witnesses), "classes": list(classes)}
    return lifecycle, recovery


class StageCoverageTests(unittest.TestCase):
    def coverage(self, lifecycle, recoveries, selected):
        rows, findings = jc.stage_coverage(lifecycle, selected, recoveries)
        return {row["stage"]: row for row in rows}, findings

    def test_a_reached_killed_and_recovered_step_is_healthy_and_the_rest_not_selected(self):
        lifecycle, recovery = stage_run("staged-2")
        rows, findings = self.coverage(lifecycle, [recovery], ["staged-2"])
        self.assertEqual(findings, [])
        row = rows["staged-2"]
        self.assertEqual((row["requested"], row["reached"], row["stopped_state"], row["frozen_stage"],
                          row["killed_exit"], row["selected_cut"], row["verdict"]),
                         ("checkpoint/staged:2", "checkpoint/staged:2", "T", "sidecar-prepared", -9,
                          "completed checkpoint 1", "healthy"))
        self.assertEqual({name for name, row in rows.items() if row["verdict"] == "not-selected"},
                         set(jc.STAGE_SCHEDULE) - {"staged-2"})

    def test_a_selected_step_never_reached_is_incomplete(self):
        rows, findings = self.coverage([{"event": "stage-unreached", "stage": "capture-1",
                                         "error": "TimeoutError: no checkpoint stop record"}], [], ["capture-1"])
        self.assertEqual(findings, [(jc.INCOMPLETE, "stage capture-1: checkpoint/capture:1 was not reached: "
                                                    "TimeoutError: no checkpoint stop record")])
        self.assertEqual(rows["capture-1"]["verdict"], jc.INCOMPLETE)
        rows, findings = self.coverage([], [], ["capture-1"])
        self.assertEqual(findings[0][1], "stage capture-1: checkpoint/capture:1 was not reached: no checkpoint-stop "
                                         "was recorded")

    def test_the_actual_record_and_frozen_files_decide_not_the_request(self):
        lifecycle, recovery = stage_run("staged-2", record={"point": "checkpoint/serialize", "occurrence": 2,
                                                            "pid": 4242})
        _, findings = self.coverage(lifecycle, [recovery], ["staged-2"])
        self.assertEqual([kind for kind, _ in findings], [jc.INVALID])
        lifecycle, recovery = stage_run("staged-2", record={"point": "checkpoint/staged", "occurrence": 2, "pid": 7})
        _, findings = self.coverage(lifecycle, [recovery], ["staged-2"])
        self.assertIn("from owned PID 4242", findings[0][1])
        lifecycle, recovery = stage_run("staged-2", frozen="staging")
        rows, findings = self.coverage(lifecycle, [recovery], ["staged-2"])
        self.assertEqual(findings, [(jc.INVALID, "stage staged-2: stopped at checkpoint/staged:2 but the frozen "
                                                 "files are stage 'staging', not 'sidecar-prepared'")])
        self.assertEqual(rows["staged-2"]["verdict"], jc.INVALID)

    def test_no_stop_state_no_kill_or_no_recovery_is_incomplete(self):
        lifecycle, recovery = stage_run("serialize-1", state="R", exit_code=0, cuts=("unchanged input",))
        _, findings = self.coverage(lifecycle, [dict(recovery, recovered=None)], ["serialize-1"])
        self.assertEqual([kind for kind, _ in findings], [jc.INCOMPLETE] * 3)

    def test_recovery_must_be_the_plan_table_cut(self):
        lifecycle, recovery = stage_run("journal-published-2", cuts=("pending checkpoint 2",), recovered=F)
        rows, findings = self.coverage(lifecycle, [recovery], ["journal-published-2"])
        self.assertEqual(findings, [(jc.RECOVERY, f"stage journal-published-2: recovered pair {F} is "
                                                  f"['pending checkpoint 2'], not the plan table's completed cut")])
        self.assertEqual(rows["journal-published-2"]["verdict"], jc.RECOVERY)

    def test_the_snapshot_oracle_class_is_the_step_verdict(self):
        lifecycle, recovery = stage_run("pair-renamed-1", cuts=("pending checkpoint 2",), recovered=F,
                                        classes=[jc.CORRECTNESS], witnesses=["duplicate-token"])
        rows, findings = self.coverage(lifecycle, [recovery], ["pair-renamed-1"])
        self.assertEqual(findings, [])  # the oracle reports its own findings
        self.assertEqual((rows["pair-renamed-1"]["verdict"], rows["pair-renamed-1"]["witnesses"]),
                         (jc.CORRECTNESS, ["duplicate-token"]))

    def double_crash(self, second_journal):
        lifecycle, recovery = stage_run("double-crash")
        journal = {"next": F, "previous": A}
        lifecycle[0]["artifacts"].update(journal=journal, stage="database-renamed")
        lifecycle.append({"event": "recovery-stop", "generation": 1, "crashed_generation": 0, "seq": 2,
                          "owned_pid": 99, "observed_state": "T", "forensic": [{"copy": "x"}],
                          "record": {"point": "checkpoint/recovery-database-restored", "occurrence": 1, "pid": 99},
                          "result": {"exit_code": -9},
                          "artifacts": {"stage": "database-renamed", "journal": second_journal, "output": A}})
        return self.coverage(lifecycle, [recovery], ["double-crash"])

    def test_double_crash_recovery_converges_to_the_same_pair(self):
        rows, findings = self.double_crash({"next": F, "previous": A})
        self.assertEqual(findings, [])
        row = rows["double-crash"]
        self.assertEqual((row["second_reached"], row["first_expected"], row["second_expected"], row["verdict"]),
                         ("checkpoint/recovery-database-restored:1", A, A, "healthy"))
        rows, findings = self.double_crash({"next": F, "previous": S0})
        self.assertEqual([kind for kind, _ in findings], [jc.RECOVERY])
        self.assertIn("repeated recovery does not converge", findings[0][1])

    def test_double_crash_needs_the_second_stop(self):
        lifecycle, recovery = stage_run("double-crash")
        _, findings = self.coverage(lifecycle, [recovery], ["double-crash"])
        self.assertEqual(findings, [(jc.INCOMPLETE, "stage double-crash: no second stop during recovery "
                                                    "(checkpoint/recovery-database-restored:1) was recorded")])


class ControlTests(unittest.TestCase):
    def results(self, witnesses, reached="checkpoint/pair-renamed:1", exit_code=-9):
        return {"recoveries": [{"witnesses": witnesses}],
                "coverage": [{"stage": "pair-renamed-1", "requested": "checkpoint/pair-renamed:1", "reached": reached,
                              "killed_exit": exit_code}]}

    def test_a_control_passes_only_with_its_designated_witness_at_its_stage(self):
        passed = jc.control_result("checkpoint-duplicate-append", self.results(["duplicate-token", "partial-transaction"]))
        self.assertEqual((passed["passed"], passed["witness"], passed["observed_witnesses"]),
                         (True, "duplicate-token", ["duplicate-token", "partial-transaction"]))
        for results in (self.results(["lost-checkpointed-update"]), self.results([]),
                        self.results(["duplicate-token"], reached=None), self.results(["duplicate-token"], exit_code=0)):
            with self.subTest(results=results):
                self.assertFalse(jc.control_result("checkpoint-duplicate-append", results)["passed"])


class WitnessTests(unittest.TestCase):
    """The snapshot oracle names the rule behind each finding (CONTROLS witnesses)."""

    def test_designated_witnesses(self):
        case = SnapshotOracleTests.lawful(None)
        rows, _ = case.build(A, rows={1: [1, 1]})
        self.assertIn("duplicate-token", rows[0]["witnesses"])
        rows, _ = SnapshotOracleTests.lawful(None).build(A, rows={1: []})
        self.assertEqual(rows[0]["witnesses"], ["lost-checkpointed-update"])
        self.assertEqual(rows[0]["classes"], [jc.CORRECTNESS])

    def test_a_database_kept_without_its_sidecar_is_a_mixed_pair(self):
        # First publication interrupted between the renames: the output has the
        # next database and no sidecar; the faulty recovery keeps it that way.
        mixed = {"database": F["database"], "waif_identities": None}
        case = Recovery(stage="database-renamed", journal=(F, None), output=mixed)
        case.completed = None
        case.txn([["append", 1, 1]], send=310, complete=320)
        rows, findings = case.build(mixed, rows={1: [1]})
        self.assertIn((jc.CORRECTNESS, f"checkpoint-crash of generation 0: mixed pair accepted: the recovered "
                                       f"database is pending checkpoint 2's, but its WAIF identities are None, not "
                                       f"{F['waif_identities']}"), findings)
        self.assertIn("mixed-pair", rows[0]["witnesses"])
        # The mixed output on disk is never itself a permitted pending cut.
        self.assertEqual(jc.pending_pairs(case.artifacts, None), [F])
        rows, findings = case.build(F, rows={1: [1]})
        self.assertEqual(findings, [])


class RecoveryObservationCodeTests(unittest.TestCase):
    def test_reply_shapes(self):
        self.assertEqual(jc.parse_recovery_observation([3, 0, [[1, 2]]], [7], 3),
                         {"epoch": 3, "tasks": 0, "rows": [[1, 2]]})
        self.assertEqual(jc.parse_recovery_observation([2, 1, []], [7], 3), {"epoch": 2, "tasks": 1, "rows": None})
        for value in ([3, 0, []], [3, 0, [[1], [2]]], [2, 0, [[1]]], [3, "0", [[1]]], {3: 0}):
            with self.subTest(value=value):
                with self.assertRaises(ValueError):
                    jc.parse_recovery_observation(value, [7], 3)


class LateRestartTests(unittest.TestCase):
    """The live lane's time limit expiring during a checkpoint-crash (barn PR #751's run 42984792666).

    Generation 13's checkpoint-crash restarted generation 14; its launch probe
    was followed 4.6 ms later by the final checkpoint's observation, with no
    client transaction between them. core.clj's closing client phase sits
    between that restart and the final checkpoint.
    """

    def lifecycle(self):
        stage = jc.barn_process.CHECKPOINT_STAGES[0]
        return [
            {"event": "observation", "generation": 13, "reason": "checkpoint-crash", "keys": [1], "ok": True,
             "value": [[1]]},
            {"event": "checkpoint-request", "generation": 13, "seq": 16, "purpose": "crash"},
            {"event": "checkpoint-stop", "generation": 13, "seq": 16, "observed_state": "T",
             "artifacts": {"stage": stage}},
            {"event": "checkpoint-crash", "generation": 13, "seq": 16, "result": {"exit_code": -9},
             "forensic": [{"source": "input.db.new", "copy": "gen-013-forensic/input.db.new"}]},
            {"event": "recovery-observation", "generation": 14, "observed_generation": 13, "keys": [1], "ok": True},
            {"event": "admit", "generation": 14, "kind": "checkpoint-crash", "restart": {"seq": 16},
             "server": {"recovered_pair": {"database": "input.db.new"}}},
            {"event": "probe", "generation": 14, "reason": "launch", "ok": True},
            {"event": "observation", "generation": 14, "reason": "checkpoint", "keys": [], "ok": True, "value": []},
            {"event": "checkpoint", "generation": 14, "result": {"final_checkpoint": {"verified": True}}},
            {"event": "admit", "generation": 15, "kind": "checkpoint", "baseline_generation": 14},
            {"event": "probe", "generation": 15, "reason": "launch", "ok": True},
        ]

    def generation_14(self, buckets):
        _, missing = jc.obligations(buckets, self.lifecycle(), families=("smoke",), live=True)
        return [(kind, message) for kind, message in missing if "generation 14" in message]

    def test_restart_with_no_closing_window_is_incomplete(self):
        crashed = [{"type": "ok", "value": [["append", 1, 1], ["r", 1, [1]]]}]
        self.assertEqual(self.generation_14({13: crashed}), [
            (jc.INCOMPLETE, "after checkpoint-crash of generation 13: generation 14 has no successful smoke "
                            "transaction with a read"),
            (jc.INCOMPLETE, "after checkpoint-crash of generation 13: generation 14 has no successful smoke "
                            "transaction with a write"),
            (jc.INCOMPLETE, "before checkpoint of generation 14: generation 14 has no successful smoke "
                            "transaction with a read"),
            (jc.INCOMPLETE, "before checkpoint of generation 14: generation 14 has no successful smoke "
                            "transaction with a write")])

    def test_closing_window_meets_the_restarted_generation_obligations(self):
        crashed = [{"type": "ok", "value": [["append", 1, 1], ["r", 1, [1]]]}]
        closing = [{"type": "ok", "value": [["append", 4000001, 1], ["r", 4000001, [1]]]}]
        self.assertEqual(self.generation_14({13: crashed, 14: closing}), [])


class TransportCampaignTests(unittest.TestCase):
    """Campaign.transport and recover() against the fake owned server."""
    server_type = FakeLiveServer
    campaign = CampaignTests.campaign

    def client(self, campaign):
        """A stand-in Jepsen client: each 10 ms one operation takes any armed
        fault, then completes :ok."""
        stop = threading.Event()
        self.addCleanup(stop.set)

        def run():
            op_id = 100
            while not stop.is_set():
                campaign.take_transport_fault(op_id, campaign.generation)
                campaign.completed(op_id, {"type": "ok"}, time.monotonic_ns())
                op_id += 1
                time.sleep(0.01)
        threading.Thread(target=run, daemon=True).start()

    def faults(self, output):
        return [row for row in jc.load_jsonl(output / "lifecycle.jsonl") if row["event"] == "transport-fault"]

    def test_client_fault_is_applied_then_probed_checkpointed_and_served_within_the_bound(self):
        campaign, log, servers, output = self.campaign(recovery_bound=5, arm_deadline=2)
        campaign.launch("initial")
        self.client(campaign)
        reply = campaign.fault("transport", "truncate-reply")
        self.assertEqual((reply["type"], reply["value"]["recovered"]), ("ok", True))
        [fault] = self.faults(output)
        recovery = fault["recovery"]
        self.assertGreaterEqual(fault["op_id"], 100)
        self.assertTrue(recovery["ok"])
        self.assertEqual((recovery["probe"]["ok"], recovery["checkpoint"]["status"]), (True, "complete"))
        self.assertGreater(recovery["client"]["id"], fault["op_id"])
        for part in ("probe", "checkpoint", "client"):
            self.assertLessEqual(recovery[part]["latency_seconds"], 5)
        rows = jc.load_jsonl(output / "lifecycle.jsonl")
        self.assertEqual([(row["event"], row.get("reason") or row.get("purpose")) for row in rows[3:]],
                         [("probe", "recovery"), ("checkpoint-request", "recovery"), ("checkpoint-complete", None),
                          ("transport-fault", None)])
        journal = jc.load_jsonl(output / "journal.jsonl")
        self.assertEqual((journal[0]["event"], journal[0]["value"]), ("fault-begin", "truncate-reply"))
        self.assertEqual([(row["event"], row["id"]) for row in journal if row["event"] == "transport-fault-applied"],
                         [("transport-fault-applied", fault["op_id"])])

    def test_pause_holds_then_resumes_and_crash_restart_relaunches(self):
        campaign, log, servers, output = self.campaign(recovery_bound=5, pause_hold=0.05)
        campaign.launch("initial")
        self.client(campaign)
        self.assertTrue(campaign.fault("transport", "pause")["value"]["recovered"])
        self.assertTrue(campaign.fault("transport", "crash-restart")["value"]["recovered"])
        pause, crash = self.faults(output)
        self.assertEqual((pause["observed_state"], pause["held_seconds"], pause["healed"]), ("T", 0.05, True))
        self.assertIn(("resume", 9000), log)
        self.assertEqual((crash["generation"], crash["crash"]), (0, {"crashed": 0, "generation": 1}))
        self.assertEqual(len(servers), 2)
        events = [row["event"] for row in jc.load_jsonl(output / "lifecycle.jsonl")]
        self.assertIn("crash", events)

    def test_stall_control_never_resumes_and_recovery_fails_at_the_bound(self):
        campaign, log, servers, output = self.campaign(control="transport-stall", recovery_bound=0.3, pause_hold=0)
        self.assertEqual(campaign.environment(), {})  # no elle fault: the ordinary binary runs it
        campaign.launch("initial")
        self.assertFalse(campaign.fault("transport", "pause")["value"]["recovered"])
        [fault] = self.faults(output)
        recovery = fault["recovery"]
        self.assertFalse(fault["healed"])
        self.assertTrue(servers[0].paused)
        self.assertNotIn(("resume", 9000), log)
        self.assertNotIn(("sigalrm", 9000), log)   # no checkpoint request to a stopped server
        self.assertEqual((recovery["ok"], recovery["probe"]["ok"]), (False, False))
        self.assertEqual(recovery["probe"]["failed_attempts"][0], "TimeoutError: timed out")
        self.assertEqual(recovery["checkpoint"], {"ok": False, "skipped": "the probe did not succeed"})
        self.assertFalse(recovery["client"]["ok"])
        self.assertIn("owned_state", recovery)

    def test_an_armed_fault_no_client_takes_is_recorded_unapplied(self):
        campaign, log, servers, output = self.campaign(recovery_bound=0.2, arm_deadline=0.05)
        campaign.launch("initial")
        campaign.fault("transport", "pre-send")
        [fault] = self.faults(output)
        self.assertIn("no client transaction took the armed fault", fault["unapplied"])
        self.assertIsNone(campaign.armed_transport)
        self.assertFalse(fault["recovery"]["client"]["ok"])


class TaskRetirementTests(unittest.TestCase):
    """A crash relaunched from an older verified pair rolls back later plants,
    and Barn reissues their task ids (run 43009839220: plant 6 got plant 3's
    tids 2236 and 2244 after the transport lane's crash-restart)."""

    def lifecycle(self, plant_one_at_4=(11, 12)):
        def plant(seq, generation, point, tids):
            return {"event": "task-plant", "seq": seq, "generation": generation, "point": point,
                    "setup": {"programmer": 90 + seq}, "tasks": [{"tid": tid, "kind": "fork", "token": seq * 100 + i}
                                                                for i, tid in enumerate(tids)]}

        def admit(generation, kind, baseline):
            return {"event": "admit", "generation": generation, "kind": kind, "baseline_generation": baseline,
                    "restart": None}

        def recovery(generation, seq, ids, results):
            return {"event": "task-recovery", "generation": generation, "plant": seq, "ok": True,
                    "state": {"ids": ids, "results": results}}

        return [
            admit(0, "initial", None),
            plant(1, 0, "graceful-checkpoint", [11, 12]),          # captured by generation 0's checkpoint
            recovery(1, 1, [11, 12], {}), admit(1, "checkpoint", 0),
            plant(2, 1, "live-checkpoint", [21, 22]),              # after the baseline: rolled back below
            {"event": "task-retire", "generation": 2, "plant": 2, "plant_generation": 1, "baseline_generation": 0},
            recovery(2, 1, [11, 12], {}), admit(2, "crash", 0),    # relaunch from generation 0's pair
            plant(3, 2, "graceful-checkpoint", [21, 23]),          # reissued tid 21
            recovery(3, 1, list(plant_one_at_4), {}),
            recovery(3, 2, [21, 23], None),                        # plant 2's object number now holds another object
            recovery(3, 3, [21, 23], {}), admit(3, "checkpoint", 2),
        ]

    def correctness(self, lifecycle):
        _, findings = jc.task_checks(lifecycle, [], [])
        return [(witness, message) for kind, witness, message in findings if kind == jc.CORRECTNESS]

    def test_retirement_follows_the_relaunched_pair_baseline(self):
        lifecycle = self.lifecycle()
        plants = {row["seq"]: row for row in lifecycle if row["event"] == "task-plant"}
        admits = {row["generation"]: row for row in lifecycle if row["event"] == "admit"}
        self.assertEqual(jc.task_retirements(plants, admits), {2: 2})

    def test_a_rolled_back_plant_is_not_judged_by_reissued_task_ids(self):
        self.assertEqual(self.correctness(self.lifecycle()), [])
        with patch.object(jc, "task_retirements", return_value={}):
            self.assertEqual(self.correctness(self.lifecycle()), [
                ("lost-task", "plant 2 at the launch of generation 3: tasks [21] are queued but their scenario "
                              "object is not valid")])

    def test_a_lost_task_of_a_plant_at_or_before_the_baseline_is_still_caught(self):
        self.assertEqual(self.correctness(self.lifecycle(plant_one_at_4=[11])), [
            ("lost-task", "plant 1 at the launch of generation 3: held tasks [12] of [11, 12] are missing from "
                          "queued_tasks")])

    def test_the_campaign_retires_and_stops_reading_rolled_back_plants(self):
        campaign, _, _, output = CampaignTests.campaign(SimpleNamespace(server_type=FakeServer, recoveries=None,
                                                                         addCleanup=self.addCleanup))
        campaign.plants = [{"seq": 1, "generation": 0}, {"seq": 2, "generation": 3}]
        campaign.retire(5, 0)
        campaign.retire(6, None)
        self.assertEqual([plant.get("retired") for plant in campaign.plants], [6, 5])
        self.assertEqual([(row["plant"], row["generation"], row["baseline_generation"])
                          for row in jc.load_jsonl(output / "lifecycle.jsonl")], [(2, 5, 0), (1, 6, None)])
        self.assertEqual(campaign.task_recovery(7, 9000), [])  # nothing left to read

    def crash_lifecycle(self, cut_after_first="unchanged input"):
        """Live plant 2 (generation 0) is absent after generation 0's
        checkpoint-crash; live plant 3 (generation 1) reissues its tid 21 and
        is recovered held after generation 1's checkpoint-crash."""
        def plant(seq, generation, tids):
            return {"event": "task-plant", "seq": seq, "generation": generation, "point": "live-checkpoint",
                    "setup": {"programmer": 90 + seq}, "tasks": [{"tid": tid, "kind": "fork", "token": seq * 100 + i}
                                                                for i, tid in enumerate(tids)]}

        def restarted(generation):
            return {"event": "admit", "generation": generation, "kind": "checkpoint-crash",
                    "baseline_generation": None, "restart": {"generation": generation - 1}}

        def recovery(generation, seq, ids, results, status):
            return {"event": "task-recovery", "generation": generation, "plant": seq, "ok": True,
                    "state": {"ids": ids, "results": results}, "status": status}

        lifecycle = [
            {"event": "admit", "generation": 0, "kind": "initial", "baseline_generation": None, "restart": None},
            plant(2, 0, [21, 22]),
            recovery(1, 2, [], None, "absent"), restarted(1),
            plant(3, 1, [21, 23]),
            recovery(2, 2, [21, 23], None, "absent"),     # plant 2's object number now holds another object
            recovery(2, 3, [21, 23], {}, "held"), restarted(2),
        ]
        cuts = [{"generation": 0, "candidate_cuts": [cut_after_first]},
                {"generation": 1, "candidate_cuts": ["completed checkpoint 2"]}]
        return lifecycle, cuts

    def test_a_plant_absent_after_its_checkpoint_crash_is_retired_from_the_next_launch(self):
        lifecycle, cuts = self.crash_lifecycle()
        plants = {row["seq"]: row for row in lifecycle if row["event"] == "task-plant"}
        admits = {row["generation"]: row for row in lifecycle if row["event"] == "admit"}
        self.assertEqual(jc.task_retirements(plants, admits, lifecycle), {2: 2})

        def correctness(retirements=jc.task_retirements):
            with patch.object(jc, "task_retirements", retirements):
                _, findings = jc.task_checks(lifecycle, [], cuts)
            return [(witness, message) for kind, witness, message in findings if kind == jc.CORRECTNESS]
        self.assertEqual(correctness(), [])
        self.assertEqual(correctness(lambda *args: {}), [
            ("lost-task", "plant 2 at the launch of generation 2: tasks [21] are queued but their scenario "
                          "object is not valid")])

    def test_absence_where_the_selected_cut_kept_the_plant_is_still_a_lost_task(self):
        lifecycle, cuts = self.crash_lifecycle(cut_after_first="completed checkpoint 1")
        _, findings = jc.task_checks(lifecycle, [], cuts)
        self.assertIn((jc.CORRECTNESS, "lost-task",
                       "plant 2 at the launch of generation 1: absent, but the recovery selected "
                       "['completed checkpoint 1'], captured after the plant"), findings)

    def test_the_campaign_retires_a_crashed_generation_plant_it_finds_absent(self):
        campaign, _, _, output = CampaignTests.campaign(SimpleNamespace(server_type=FakeServer, recoveries=None,
                                                                         addCleanup=self.addCleanup))
        campaign.plants = [{"seq": 1, "generation": 0, "setup": {}, "tasks": [{"tid": 5}]},
                           {"seq": 2, "generation": 3, "setup": {}, "tasks": [{"tid": 6}]}]
        with patch.object(jc, "task_state_code", return_value="state"), \
             patch.object(jc, "parse_task_state", return_value={"ids": [], "results": None}):
            campaign.task_recovery(4, 9000, {"generation": 3, "kind": "interrupted-checkpoint-output"})
        self.assertEqual([plant.get("retired") for plant in campaign.plants], [None, 5])
        retire = [row for row in jc.load_jsonl(output / "lifecycle.jsonl") if row["event"] == "task-retire"]
        self.assertEqual([(row["plant"], row["generation"], row["absent_at"]) for row in retire], [(2, 5, 4)])


def transport_evidence():
    """A pre-send fault (operation 1) and a disconnect-after-send fault
    (operation 2), each healed and recovered by client operations 3 and 4."""
    def recovery(heal_ns, client):
        return {"ok": True, "heal_ns": heal_ns, "bound_seconds": 10,
                "probe": {"ok": True, "latency_seconds": 0.3},
                "checkpoint": {"ok": True, "status": "complete", "latency_seconds": 0.32},
                "client": {"ok": True, "id": client, "latency_seconds": 0.2, "failures": {"info:transport": 1}}}
    journal = [
        {"event": "request", "id": 1, "value": [["append", 1, 1]]},
        {"event": "complete", "id": 1, "type": "fail", "error": {"kind": "injected-pre-send"}, "monotonic_ns": 900},
        {"event": "request", "id": 2, "value": [["append", 1, 2]]},
        {"event": "send", "id": 2, "generation": 0, "transport_fault": "disconnect-after-send", "monotonic_ns": 1500},
        {"event": "complete", "id": 2, "type": "info", "error": {"kind": "transport"}, "monotonic_ns": 1600},
        {"event": "send", "id": 3, "generation": 0, "monotonic_ns": 1100},
        {"event": "complete", "id": 3, "type": "ok", "monotonic_ns": 1200},
        {"event": "send", "id": 4, "generation": 0, "monotonic_ns": 2100},
        {"event": "complete", "id": 4, "type": "ok", "monotonic_ns": 2200},
    ]
    lifecycle = [
        {"event": "transport-fault", "fault_seq": 1, "kind": "pre-send", "generation": 0, "op_id": 1,
         "recovery": recovery(1000, 3)},
        {"event": "transport-fault", "fault_seq": 2, "kind": "disconnect-after-send", "generation": 0, "op_id": 2,
         "recovery": recovery(2000, 4)},
    ]
    return lifecycle, journal


class TransportCheckTests(unittest.TestCase):
    KINDS = ["pre-send", "disconnect-after-send"]

    def check(self, lifecycle, journal, kinds=KINDS):
        return jc.transport_checks(lifecycle, journal, kinds)

    def test_healthy_faults_are_classified_covered_and_recovered(self):
        results, findings = self.check(*transport_evidence())
        self.assertEqual(findings, [])
        self.assertEqual(results["applied"], {"pre-send": 1, "disconnect-after-send": 1})
        self.assertEqual([(row["op_id"], row["sent"], row["outcome"]) for row in results["faults"]],
                         [(1, False, "fail"), (2, True, "info")])
        self.assertEqual(results["max_latency_seconds"]["pre-send"], {"probe": 0.3, "checkpoint": 0.32, "client": 0.2})

    def test_a_sent_pre_send_operation_or_an_ok_in_flight_operation_is_invalid(self):
        lifecycle, journal = transport_evidence()
        journal.append({"event": "send", "id": 1, "generation": 0, "monotonic_ns": 950})
        journal[4] = dict(journal[4], type="ok")
        _, findings = self.check(lifecycle, journal)
        self.assertEqual([(kind, witness) for kind, witness, _ in findings],
                         [(jc.INVALID, "transport-misclassified"), (jc.INVALID, "transport-misclassified"),
                          (jc.INCOMPLETE, "transport-coverage"), (jc.INCOMPLETE, "transport-coverage")])
        self.assertIn("operation 1: sent", findings[0][2])
        self.assertIn("operation 2: sent (send fault 'disconnect-after-send'), completed 'ok'", findings[1][2])

    def test_a_stalled_recovery_is_a_recovery_failure_with_its_raw_evidence(self):
        lifecycle, journal = transport_evidence()
        lifecycle[1]["recovery"] = {"ok": False, "heal_ns": 2000, "bound_seconds": 10,
                                    "probe": {"ok": False, "failed_attempts": ["TimeoutError: timed out"]},
                                    "checkpoint": {"ok": False, "skipped": "the probe did not succeed"},
                                    "client": {"ok": False, "failures": {"info:transport": 8}}, "owned_state": "T"}
        results, findings = self.check(lifecycle, journal)
        [(kind, witness, message)] = findings
        self.assertEqual((kind, witness), (jc.RECOVERY, "stalled-recovery"))
        for evidence in ("TimeoutError: timed out", "the probe did not succeed", "info:transport", "state 'T'"):
            self.assertIn(evidence, message)
        self.assertEqual(results["witnesses"], ["stalled-recovery"])

    def test_recovery_must_name_a_client_ok_sent_after_the_heal(self):
        lifecycle, journal = transport_evidence()
        lifecycle[1]["recovery"]["client"]["id"] = 3   # sent at 1100, before the heal at 2000
        _, findings = self.check(lifecycle, journal)
        self.assertEqual([(kind, witness) for kind, witness, _ in findings], [(jc.INVALID, "recovery-evidence")])

    def test_unapplied_or_missing_kinds_are_incomplete(self):
        lifecycle, journal = transport_evidence()
        del lifecycle[0]["op_id"]
        lifecycle[0]["unapplied"] = "no client transaction took the armed fault within 10.0s"
        _, findings = self.check(lifecycle, journal, self.KINDS + ["pause"])
        self.assertEqual([(kind, witness) for kind, witness, _ in findings],
                         [(jc.INCOMPLETE, "transport-coverage")] * 3)
        self.assertIn("zero applied pre-send", findings[1][2])
        self.assertIn("zero applied pause", findings[2][2])

    def test_late_replies_reconcile_only_for_sent_unknown_operations(self):
        history = [op(0, "invoke", [["r", 1, None]]),
                   op(0, "info", [["r", 1, None]], generation=0, error="transport", op_id=1)]
        base = [{"event": "request", "id": 1, "client": 0, "value": [["r", 1, None]]},
                {"event": "send", "id": 1, "generation": 0},
                {"event": "complete", "id": 1, "type": "info", "generation": 0}]
        late = {"event": "late-reply", "id": 1, "generation": 0, "ok": True, "raw": "PREFIX\n[[1]]\nSUFFIX"}
        _, counts, contradictions = jc.reconcile(history, base + [late])
        self.assertEqual((counts["late_replies"], contradictions), (1, []))
        _, _, contradictions = jc.reconcile(history, base + [dict(late, generation=1)])
        self.assertEqual(contradictions, ["journal late reply for operation 1 names generation 1, sent in 0"])
        ok_history = [history[0], op(0, "ok", [["r", 1, [1]]], generation=0, op_id=1)]
        _, _, contradictions = jc.reconcile(ok_history, base[:2] + [dict(base[2], type="ok", value=[["r", 1, [1]]]),
                                                                   late])
        self.assertEqual(contradictions, ["journal late reply for operation 1, which was not completed :info"])

    def test_stall_control_passes_only_on_its_witness(self):
        found = {"findings": [{"class": jc.RECOVERY, "message": "m", "witness": "stalled-recovery"}]}
        self.assertTrue(jc.control_result("transport-stall", found)["passed"])
        self.assertFalse(jc.control_result("transport-stall", {"findings": []})["passed"])

    def test_transport_arguments(self):
        root = Path(tempfile.mkdtemp())
        self.addCleanup(shutil.rmtree, root)
        (root / "elle.jar").write_bytes(b"jar")
        common = ["--elle-jar", str(root / "elle.jar"), "--barn", "b", "--db", "d", "--jepsen-jar", "j"]
        for extra in (["--transport-kinds", "pause,bogus"], ["--transport-kinds", "pause,pause"],
                      ["--control", "transport-stall"]):
            with self.subTest(extra=extra), contextlib.redirect_stderr(io.StringIO()):
                with self.assertRaises(SystemExit):
                    jc.main(common + ["--output", str(root / "refused")] + extra)
        seen = []
        with patch.object(jc, "run_campaign", side_effect=lambda args, output: seen.append(
                (args.transport_kinds, args.phase_transport))), \
             patch.object(jc, "analyze", return_value=({}, [])), contextlib.redirect_stdout(io.StringIO()):
            jc.main(common + ["--output", str(root / "a")])
            jc.main(common + ["--output", str(root / "b"), "--control", "transport-stall", "--phase-transport", "20"])
        self.assertEqual(seen, [(list(jc.TRANSPORT_KINDS), 0), (["pause"], 20)])

    def test_jepsen_gets_the_transport_tail(self):
        # Clients run this long after the last transport fault may begin
        # (tests/jepsen-checkpoint generator): its longest wait before the heal
        # plus the recovery bound, so a fault begun at the phase limit still
        # gets client operations after its heal.
        self.assertEqual(jc.TRANSPORT_TAIL, max(jc.ARM_DEADLINE + jc.ARM_GRACE, jc.PAUSE_HOLD) + jc.RECOVERY_BOUND)
        root = Path(tempfile.mkdtemp())
        self.addCleanup(shutil.rmtree, root)
        (root / "barn").write_bytes(b"")
        (root / "jepsen.jar").write_bytes(b"")
        args = SimpleNamespace(barn=root / "barn", db=root / "db", seed=1, stages=[], control=None, tasks=False,
                               workloads=["smoke"], dwell=0, leak_check=False, commit_log=False, power_cut=None, java="java",
                               jepsen_jar=root / "jepsen.jar", phase1=0, phase3=0, phase_live=0, rate=1,
                               phase_transport=20, transport_kinds=["pause"], stage_seconds=10, concurrency=1,
                               jepsen_timeout=1)
        commands = []
        with patch.object(jc, "Campaign"), patch.object(jc, "AdapterServer") as adapter, \
             patch.object(jc, "socket_transport_factory"), patch.object(jc, "provenance", return_value={}), \
             patch.object(jc.subprocess, "run", side_effect=lambda command, **_: commands.append(command)
                          or SimpleNamespace(returncode=0)):
            adapter.return_value.server_address = ("127.0.0.1", 1)
            jc.run_campaign(args, root)
        command = commands[0]
        self.assertEqual(command[command.index("--transport-tail") + 1], str(jc.TRANSPORT_TAIL))


if __name__ == "__main__":
    unittest.main()
