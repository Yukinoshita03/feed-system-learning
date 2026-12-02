from concurrent.futures import ThreadPoolExecutor
from threading import Barrier

import allure
import pytest
import requests

from test_comments import call
from test_notifications import await_notifications


pytestmark = [allure.feature("评论回复")]


@pytest.fixture
def reply_context(api_base_url, http, create_account, login_account):
    users = [login_account(create_account()) for _ in range(3)]
    headers = [{"Authorization": "Bearer " + user["token"]} for user in users]
    videos = [
        call(http, api_base_url, "/video/publish", {
            "title": f"评论回复测试 {index}",
            "play_url": "/static/clip.mp4",
            "cover_url": "/static/cover.png",
        }, headers[0])
        for index in range(2)
    ]
    yield users, headers, videos
    for video in videos:
        http.post(api_base_url + "/video/delete", json={"id": video["id"]}, headers=headers[0], timeout=10)


def publish(http, base, video_id, content, headers, reply_to_id=None):
    body = {"video_id": video_id, "content": content}
    if reply_to_id is not None:
        body["reply_to_id"] = reply_to_id
    return call(http, base, "/comment/publish", body, headers, 201)["comment"]


def test_reply_hierarchy_notifications_and_deletion(api_base_url, http, reply_context, await_video_counts):
    users, headers, videos = reply_context
    video_id = videos[0]["id"]
    root = publish(http, api_base_url, video_id, "一级评论", headers[1])
    reply = publish(http, api_base_url, video_id, "回复一级评论", headers[2], root["id"])
    nested = publish(http, api_base_url, video_id, "回复另一条回复", headers[0], reply["id"])
    self_reply = publish(http, api_base_url, video_id, "回复自己", headers[2], reply["id"])

    assert root["root_id"] is None and root["reply_to_id"] is None
    assert (reply["root_id"], reply["reply_to_id"]) == (root["id"], root["id"])
    assert (nested["root_id"], nested["reply_to_id"]) == (root["id"], reply["id"])
    assert (self_reply["root_id"], self_reply["reply_to_id"]) == (root["id"], reply["id"])
    await_video_counts(video_id, comments_count=4)

    threads = call(http, api_base_url, "/comment/listThreads", {"video_id": video_id})
    assert [item["id"] for item in threads["comments"]] == [root["id"]]
    first = call(http, api_base_url, "/comment/listReplies", {"root_id": root["id"], "limit": 2})
    assert [item["id"] for item in first["comments"]] == [self_reply["id"], nested["id"]]
    assert first["has_more"] is True and first["next_id"] == nested["id"]
    assert first["comments"][1]["reply_to_username"] == users[2]["username"]
    second = call(http, api_base_url, "/comment/listReplies", {
        "root_id": root["id"], "limit": 2, "before_id": first["next_id"],
    })
    assert [item["id"] for item in second["comments"]] == [reply["id"]]
    assert second["has_more"] is False
    assert second["comments"][0]["reply_to_username"] == users[1]["username"]

    owner_messages = await_notifications(http, api_base_url, headers[0], 1)
    root_messages = await_notifications(http, api_base_url, headers[1], 1)
    reply_messages = await_notifications(http, api_base_url, headers[2], 1)
    assert (owner_messages[0]["actor_id"], owner_messages[0]["content"]) == (
        users[1]["account_id"], "评论了你的视频",
    )
    assert (root_messages[0]["actor_id"], root_messages[0]["content"]) == (
        users[2]["account_id"], "回复了你的评论",
    )
    assert (reply_messages[0]["actor_id"], reply_messages[0]["content"]) == (
        users[0]["account_id"], "回复了你的评论",
    )

    call(http, api_base_url, "/comment/delete", {"comment_id": root["id"]}, headers[1])
    await_video_counts(video_id, comments_count=3)
    threads = call(http, api_base_url, "/comment/listThreads", {"video_id": video_id})
    assert [(item["id"], item["is_deleted"], item["content"]) for item in threads["comments"]] == [
        (root["id"], True, ""),
    ]
    replies = call(http, api_base_url, "/comment/listReplies", {"root_id": root["id"]})
    assert {item["id"] for item in replies["comments"]} == {reply["id"], nested["id"], self_reply["id"]}
    legacy = call(http, api_base_url, "/comment/list", {"video_id": video_id})
    assert {item["id"] for item in legacy["comments"]} == {reply["id"], nested["id"], self_reply["id"]}
    call(http, api_base_url, "/comment/publish", {
        "video_id": video_id, "content": "回复已删除的评论", "reply_to_id": root["id"],
    }, headers[0], 404)

    call(http, api_base_url, "/comment/delete", {"comment_id": reply["id"]}, headers[2])
    await_video_counts(video_id, comments_count=2)
    replies = call(http, api_base_url, "/comment/listReplies", {"root_id": root["id"]})
    by_id = {item["id"]: item for item in replies["comments"]}
    assert by_id[reply["id"]]["is_deleted"] is True and by_id[reply["id"]]["content"] == ""
    assert by_id[nested["id"]]["reply_to_id"] == reply["id"]
    assert by_id[nested["id"]]["reply_to_username"] == users[2]["username"]
    call(http, api_base_url, "/comment/delete", {"comment_id": reply["id"]}, headers[2], 404)


def test_reply_validation_permissions_and_thread_pagination(api_base_url, http, reply_context):
    _, headers, videos = reply_context
    video_id, other_video_id = (video["id"] for video in videos)
    roots = [publish(http, api_base_url, video_id, str(index), headers[1]) for index in range(3)]
    reply = publish(http, api_base_url, video_id, "回复", headers[2], roots[0]["id"])

    first = call(http, api_base_url, "/comment/listThreads", {"video_id": video_id, "limit": 2})
    assert [item["id"] for item in first["comments"]] == [roots[2]["id"], roots[1]["id"]]
    assert first["has_more"] is True
    second = call(http, api_base_url, "/comment/listThreads", {
        "video_id": video_id, "limit": 2, "before_id": first["next_id"],
    })
    assert [item["id"] for item in second["comments"]] == [roots[0]["id"]]
    assert second["has_more"] is False

    call(http, api_base_url, "/comment/publish", {
        "video_id": other_video_id, "content": "跨视频回复", "reply_to_id": roots[0]["id"],
    }, headers[0], 404)
    call(http, api_base_url, "/comment/publish", {
        "video_id": video_id, "content": "无效 ID", "reply_to_id": 0,
    }, headers[0], 400)
    call(http, api_base_url, "/comment/publish", {
        "video_id": video_id, "content": "无登录", "reply_to_id": roots[0]["id"],
    }, status=401)
    call(http, api_base_url, "/comment/listReplies", {"root_id": 0}, status=400)
    call(http, api_base_url, "/comment/listReplies", {"root_id": reply["id"]}, status=404)
    call(http, api_base_url, "/comment/listReplies", {"root_id": roots[0]["id"], "limit": 101}, status=400)
    call(http, api_base_url, "/comment/delete", {"comment_id": roots[0]["id"]}, headers[2], 403)


def test_reply_racing_with_root_deletion(api_base_url, http, reply_context, await_video_counts):
    _, headers, videos = reply_context
    video_id = videos[0]["id"]
    root = publish(http, api_base_url, video_id, "并发根评论", headers[1])
    await_video_counts(video_id, comments_count=1)
    start = Barrier(9)

    def post_reply(index):
        start.wait(timeout=10)
        response = requests.post(api_base_url + "/comment/publish", json={
            "video_id": video_id, "content": f"并发回复 {index}", "reply_to_id": root["id"],
        }, headers=headers[2], timeout=15)
        return response.status_code, response.json()

    def delete_root():
        start.wait(timeout=10)
        response = requests.post(api_base_url + "/comment/delete", json={"comment_id": root["id"]},
                                 headers=headers[1], timeout=15)
        return response.status_code, response.json()

    with ThreadPoolExecutor(max_workers=9) as pool:
        futures = [pool.submit(post_reply, index) for index in range(8)]
        deleted = pool.submit(delete_root)
        results = [future.result() for future in futures]
        assert deleted.result()[0] == 200

    assert all(status in (201, 404) for status, _ in results), results
    created = [body["comment"] for status, body in results if status == 201]
    assert all(item["root_id"] == root["id"] and item["reply_to_id"] == root["id"] for item in created)
    await_video_counts(video_id, comments_count=len(created))
    replies = call(http, api_base_url, "/comment/listReplies", {"root_id": root["id"]})
    assert {item["id"] for item in replies["comments"]} == {item["id"] for item in created}
    call(http, api_base_url, "/comment/publish", {
        "video_id": video_id, "content": "删除完成后的回复", "reply_to_id": root["id"],
    }, headers[0], 404)
