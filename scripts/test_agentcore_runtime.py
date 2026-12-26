"""Tests of agentcore-runtime.py with boto3 stubbed: run with `python3 -I -m unittest discover -s scripts -p 'test_agentcore_runtime.py'`."""
import importlib.util, os, sys, types, unittest
from unittest import mock

sys.modules.setdefault("boto3", types.ModuleType("boto3"))
_spec = importlib.util.spec_from_file_location("agentcore_runtime", os.path.join(os.path.dirname(os.path.abspath(__file__)), "agentcore-runtime.py"))
ar = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(ar)


class Ctl:
    """A stand-in for the bedrock-agentcore-control client."""

    def __init__(self, current=None):
        self.created, self.updated, self.current = [], [], current or {}
        self.exceptions = types.SimpleNamespace(ValidationException=type("V", (Exception,), {}))
        members = {k: None for k in ("agentRuntimeId", "clientToken", "networkConfiguration", "environmentVariables", "roleArn", "agentRuntimeArtifact")}
        shape = types.SimpleNamespace(input_shape=types.SimpleNamespace(members=members))
        self.meta = types.SimpleNamespace(service_model=types.SimpleNamespace(operation_model=lambda name: shape))

    def create_agent_runtime(self, **kw):
        self.created.append(kw)
        return {"agentRuntimeArn": "arn:x", "agentRuntimeId": "rid"}

    def get_agent_runtime(self, agentRuntimeId):
        return dict(self.current, status="READY")

    def update_agent_runtime(self, **kw):
        self.updated.append(kw)


def run(ctl, argv):
    with mock.patch.object(ar, "control", return_value=ctl), mock.patch.object(ar.time, "sleep"):
        ar.main(argv)


BASE = ["create", "--name", "n", "--image", "i", "--role-arn", "r"]


class CreateTest(unittest.TestCase):
    def test_public_by_default(self):
        ctl = Ctl()
        run(ctl, BASE)
        self.assertEqual(ctl.created[0]["networkConfiguration"], {"networkMode": "PUBLIC"})

    def test_vpc_with_repeated_flags(self):
        ctl = Ctl()
        run(ctl, BASE + ["--subnet", "subnet-1", "--subnet", "subnet-2", "--security-group", "sg-1"])
        self.assertEqual(ctl.created[0]["networkConfiguration"], {"networkMode": "VPC", "networkModeConfig": {"subnets": ["subnet-1", "subnet-2"], "securityGroups": ["sg-1"]}})

    def test_one_without_the_other_is_refused_before_any_aws_call(self):
        for extra in (["--subnet", "subnet-1"], ["--security-group", "sg-1"]):
            with mock.patch.object(ar, "control", side_effect=AssertionError("AWS reached")):
                with self.assertRaises(SystemExit) as e:
                    ar.main(BASE + extra)
            self.assertNotEqual(e.exception.code, 0)
            self.assertIn("needs both", str(e.exception.code))


class SetHashTest(unittest.TestCase):
    def test_keeps_the_vpc_configuration(self):
        vpc = {"networkMode": "VPC", "networkModeConfig": {"subnets": ["subnet-1"], "securityGroups": ["sg-1"]}}
        ctl = Ctl({"networkConfiguration": vpc, "environmentVariables": {"A": "b"}, "roleArn": "r"})
        run(ctl, ["set-hash", "--id", "rid", "--hash", "h" * 64])
        u = ctl.updated[0]
        self.assertEqual(u["networkConfiguration"], vpc)
        self.assertEqual(u["environmentVariables"], {"A": "b", "WORKSPACE_TOKEN_HASH": "h" * 64})
        self.assertEqual(u["agentRuntimeId"], "rid")

    def test_drops_the_s3_endpoint_flag_the_service_refuses_back(self):
        # get_agent_runtime reports requireServiceS3Endpoint though create never
        # sent it, and UpdateAgentRuntime refuses the field on a newer runtime
        read = {"networkMode": "VPC", "networkModeConfig": {"subnets": ["subnet-1"], "securityGroups": ["sg-1"], "requireServiceS3Endpoint": False}}
        ctl = Ctl({"networkConfiguration": read, "environmentVariables": {}, "roleArn": "r"})
        run(ctl, ["set-hash", "--id", "rid", "--hash", "h" * 64])
        self.assertEqual(ctl.updated[0]["networkConfiguration"],
                         {"networkMode": "VPC", "networkModeConfig": {"subnets": ["subnet-1"], "securityGroups": ["sg-1"]}})
        self.assertIn("requireServiceS3Endpoint", read["networkModeConfig"], "the reply read is not changed in place")


if __name__ == "__main__":
    unittest.main()
