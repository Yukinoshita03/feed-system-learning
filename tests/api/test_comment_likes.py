from concurrent.futures import ThreadPoolExecutor
from threading import Barrier

import allure
import requests

from test_comment_replies import publish, reply_context
from test_comments import call
from test_notifications import await_notifications


pytestmark = [allure.feature("评论点赞")]


def test_like_root_and_reply_are_visible_to_the_current_user(api_base_url, http, reply_context, await_video_counts):
    _, headers, videos = reply_context
    video_id = videos[0]["id"]
    root = publish(http, api_base_url, video_id, "一级评论", headers[1])
    reply = publish(http, api_base_url, video_id, "子评论", headers[2], root["id"])

    for comment in (root, reply):
        result = call(http, api_base_url, "/comment/like", {"comment_id": comment["id"]}, headers[0])
        assert result["is_liked"] is True and result["changed"] is True

    roots = call(http, api_base_url, "/comment/listThreads", {"video_id": video_id}, headers[0])
    replies = call(http, api_base_url, "/comment/listReplies", {"root_id": root["id"]}, headers[0])
    assert (roots["comments"][0]["id"], roots["comments"][0]["likes_count"], roots["comments"][0]["is_liked"]) == (root["id"], 1, True)
    assert (replies["comments"][0]["id"], replies["comments"][0]["likes_count"], replies["comments"][0]["is_liked"]) == (reply["id"], 1, True)

    guest = call(http, api_base_url, "/comment/listReplies", {"root_id": root["id"]})
    assert (guest["comments"][0]["likes_count"], guest["comments"][0]["is_liked"]) == (1, False)
    await_video_counts(video_id, comments_count=2, likes_count=0)


def test_comment_like_idempotency_and_notification_recipient(api_base_url, http, reply_context):
    users, headers, videos = reply_context
    video_id = videos[0]["id"]
    root = publish(http, api_base_url, video_id, "自己发布的评论", headers[0])
    reply = publish(http, api_base_url, video_id, "自己发布的回复", headers[0], root["id"])
    body = {"comment_id": reply["id"], "account_id": users[2]["account_id"]}

    first = call(http, api_base_url, "/comment/like", body, headers[1])
    duplicate = call(http, api_base_url, "/comment/like", body, headers[1])
    assert (first["is_liked"], first["changed"]) == (True, True)
    assert (duplicate["is_liked"], duplicate["changed"]) == (True, False)
    messages = await_notifications(http, api_base_url, headers[0], 1)
    assert (messages[0]["kind"], messages[0]["comment_id"], messages[0]["video_id"]) == (
        "comment_like", reply["id"], video_id,
    )
    assert (messages[0]["actor_id"], messages[0]["receiver_id"], messages[0]["content"]) == (
        users[1]["account_id"], users[0]["account_id"], "赞了你的评论",
    )

    self_like = call(http, api_base_url, "/comment/like", {"comment_id": reply["id"]}, headers[0])
    assert self_like["changed"] is True
    assert len(call(http, api_base_url, "/notification/list", {}, headers[0])["messages"]) == 1
    assert call(http, api_base_url, "/comment/unlike", body, headers[1])["changed"] is True
    assert call(http, api_base_url, "/comment/unlike", body, headers[1])["changed"] is False
    assert call(http, api_base_url, "/comment/like", body, headers[1])["changed"] is True
    messages = await_notifications(http, api_base_url, headers[0], 2)
    assert len({message["id"] for message in messages}) == 2
    assert all(message["comment_id"] == reply["id"] and message["actor_id"] == users[1]["account_id"] for message in messages)

    call(http, api_base_url, "/comment/like", {"comment_id": root["id"]}, headers[2])
    await_notifications(http, api_base_url, headers[0], 3)
    roots = call(http, api_base_url, "/comment/listThreads", {"video_id": video_id}, headers[2])
    replies = call(http, api_base_url, "/comment/listReplies", {"root_id": root["id"]}, headers[1])
    assert (roots["comments"][0]["likes_count"], roots["comments"][0]["is_liked"]) == (1, True)
    assert (replies["comments"][0]["likes_count"], replies["comments"][0]["is_liked"]) == (2, True)


def test_deleted_root_does_not_disable_active_reply_likes(api_base_url, http, reply_context):
    _, headers, videos = reply_context
    video_id = videos[0]["id"]
    root = publish(http, api_base_url, video_id, "一级评论", headers[1])
    reply = publish(http, api_base_url, video_id, "仍然有效的回复", headers[2], root["id"])
    nested = publish(http, api_base_url, video_id, "回复的回复", headers[0], reply["id"])
    for comment in (root, reply):
        call(http, api_base_url, "/comment/like", {"comment_id": comment["id"]}, headers[0])

    call(http, api_base_url, "/comment/delete", {"comment_id": root["id"]}, headers[1])
    roots = call(http, api_base_url, "/comment/listThreads", {"video_id": video_id}, headers[0])
    tombstone = roots["comments"][0]
    assert (tombstone["id"], tombstone["is_deleted"], tombstone["likes_count"], tombstone["is_liked"]) == (
        root["id"], True, 0, False,
    )
    for endpoint in ("like", "unlike"):
        call(http, api_base_url, "/comment/" + endpoint, {"comment_id": root["id"]}, headers[0], 404)

    page = call(http, api_base_url, "/comment/listReplies", {"root_id": root["id"]}, headers[0])
    by_id = {item["id"]: item for item in page["comments"]}
    assert (by_id[reply["id"]]["likes_count"], by_id[reply["id"]]["is_liked"]) == (1, True)
    assert call(http, api_base_url, "/comment/like", {"comment_id": nested["id"]}, headers[1])["changed"] is True

    legacy = call(http, api_base_url, "/comment/list", {"video_id": video_id})
    assert {item["id"] for item in legacy["comments"]} == {reply["id"], nested["id"]}
    assert all("likes_count" not in item and "is_liked" not in item for item in legacy["comments"])

    call(http, api_base_url, "/comment/delete", {"comment_id": reply["id"]}, headers[2])
    page = call(http, api_base_url, "/comment/listReplies", {"root_id": root["id"]}, headers[0])
    by_id = {item["id"]: item for item in page["comments"]}
    assert (by_id[reply["id"]]["is_deleted"], by_id[reply["id"]]["likes_count"], by_id[reply["id"]]["is_liked"]) == (True, 0, False)
    assert (by_id[nested["id"]]["is_deleted"], by_id[nested["id"]]["likes_count"]) == (False, 1)


def test_comment_like_validation_and_optional_login(api_base_url, http, reply_context):
    _, headers, videos = reply_context
    video_id = videos[0]["id"]
    root = publish(http, api_base_url, video_id, "校验评论", headers[1])
    for endpoint in ("/comment/like", "/comment/unlike"):
        call(http, api_base_url, endpoint, {"comment_id": root["id"]}, status=401)
        for body in ({}, {"comment_id": 0}, {"comment_id": -1}, {"comment_id": "bad"}):
            call(http, api_base_url, endpoint, body, headers[0], 400)
        call(http, api_base_url, endpoint, {"comment_id": 4294967295}, headers[0], 404)

    invalid = {"Authorization": "Bearer invalid-token"}
    call(http, api_base_url, "/comment/listThreads", {"video_id": video_id}, invalid, 401)
    call(http, api_base_url, "/comment/listReplies", {"root_id": root["id"]}, invalid, 401)
    call(http, api_base_url, "/comment/list", {"video_id": video_id}, invalid)
    page = call(http, api_base_url, "/comment/listThreads", {"video_id": video_id})
    assert (page["comments"][0]["likes_count"], page["comments"][0]["is_liked"]) == (0, False)


def test_reply_like_counts_follow_cursor_and_viewer(api_base_url, http, reply_context):
    _, headers, videos = reply_context
    video_id = videos[0]["id"]
    root = publish(http, api_base_url, video_id, "分页根评论", headers[1])
    replies = [publish(http, api_base_url, video_id, f"回复 {index}", headers[2], root["id"]) for index in range(3)]
    for comment, auth in ((replies[0], headers[0]), (replies[0], headers[1]), (replies[1], headers[1])):
        call(http, api_base_url, "/comment/like", {"comment_id": comment["id"]}, auth)

    first = call(http, api_base_url, "/comment/listReplies", {"root_id": root["id"], "limit": 2}, headers[0])
    assert [(item["id"], item["likes_count"], item["is_liked"]) for item in first["comments"]] == [
        (replies[2]["id"], 0, False), (replies[1]["id"], 1, False),
    ]
    assert first["has_more"] is True and first["next_id"] == replies[1]["id"]
    new_reply = publish(http, api_base_url, video_id, "分页之后的回复", headers[2], root["id"])
    second = call(http, api_base_url, "/comment/listReplies", {
        "root_id": root["id"], "limit": 2, "before_id": first["next_id"],
    }, headers[0])
    assert [(item["id"], item["likes_count"], item["is_liked"]) for item in second["comments"]] == [
        (replies[0]["id"], 2, True),
    ]
    assert second["has_more"] is False

    other = call(http, api_base_url, "/comment/listReplies", {"root_id": root["id"]}, headers[1])
    by_id = {item["id"]: item for item in other["comments"]}
    assert (by_id[replies[0]["id"]]["is_liked"], by_id[replies[1]["id"]]["is_liked"], by_id[new_reply["id"]]["is_liked"]) == (True, True, False)
    guest = call(http, api_base_url, "/comment/listReplies", {"root_id": root["id"]})
    assert all(item["is_liked"] is False for item in guest["comments"])


def test_concurrent_duplicate_reply_likes_are_idempotent(api_base_url, http, reply_context):
    users, headers, videos = reply_context
    video_id = videos[0]["id"]
    root = publish(http, api_base_url, video_id, "并发根评论", headers[1])
    reply = publish(http, api_base_url, video_id, "并发子评论", headers[2], root["id"])

    def run_requests(endpoint):
        start = Barrier(16)

        def request(_):
            start.wait(timeout=10)
            return call(requests, api_base_url, endpoint, {"comment_id": reply["id"]}, headers[0])

        with ThreadPoolExecutor(max_workers=16) as pool:
            return list(pool.map(request, range(16)))

    likes = run_requests("/comment/like")
    assert sum(result["changed"] for result in likes) == 1
    assert all(result["is_liked"] is True for result in likes)
    page = call(http, api_base_url, "/comment/listReplies", {"root_id": root["id"]}, headers[0])
    assert (page["comments"][0]["likes_count"], page["comments"][0]["is_liked"]) == (1, True)
    messages = await_notifications(http, api_base_url, headers[2], 1)
    assert (messages[0]["actor_id"], messages[0]["comment_id"]) == (users[0]["account_id"], reply["id"])

    unlikes = run_requests("/comment/unlike")
    assert sum(result["changed"] for result in unlikes) == 1
    assert all(result["is_liked"] is False for result in unlikes)
    page = call(http, api_base_url, "/comment/listReplies", {"root_id": root["id"]}, headers[0])
    assert (page["comments"][0]["likes_count"], page["comments"][0]["is_liked"]) == (0, False)
    assert len(call(http, api_base_url, "/notification/list", {}, headers[2])["messages"]) == 1


def test_comment_like_racing_with_reply_deletion(api_base_url, http, reply_context, await_video_counts):
    _, headers, videos = reply_context
    video_id = videos[0]["id"]
    root = publish(http, api_base_url, video_id, "并发删除根评论", headers[1])
    reply = publish(http, api_base_url, video_id, "并发删除子评论", headers[2], root["id"])
    start = Barrier(13)

    def like(_):
        start.wait(timeout=10)
        response = requests.post(api_base_url + "/comment/like", json={"comment_id": reply["id"]},
                                 headers=headers[0], timeout=15)
        return response.status_code, response.json()

    def delete():
        start.wait(timeout=10)
        response = requests.post(api_base_url + "/comment/delete", json={"comment_id": reply["id"]},
                                 headers=headers[2], timeout=15)
        return response.status_code, response.json()

    with ThreadPoolExecutor(max_workers=13) as pool:
        like_futures = [pool.submit(like, index) for index in range(12)]
        deleted = pool.submit(delete)
        results = [future.result() for future in like_futures]
        assert deleted.result()[0] == 200

    assert all(status in (200, 404) for status, _ in results), results
    assert sum(body["changed"] for status, body in results if status == 200) <= 1
    for endpoint in ("/comment/like", "/comment/unlike"):
        call(http, api_base_url, endpoint, {"comment_id": reply["id"]}, headers[0], 404)
    page = call(http, api_base_url, "/comment/listReplies", {"root_id": root["id"]}, headers[0])
    tombstone = page["comments"][0]
    assert (tombstone["id"], tombstone["is_deleted"], tombstone["likes_count"], tombstone["is_liked"]) == (
        reply["id"], True, 0, False,
    )
    await_video_counts(video_id, comments_count=1)


def test_video_deletion_removes_comment_like_targets(api_base_url, http, reply_context):
    _, headers, videos = reply_context
    video_id = videos[0]["id"]
    root = publish(http, api_base_url, video_id, "即将删除的视频评论", headers[1])
    reply = publish(http, api_base_url, video_id, "即将删除的视频回复", headers[2], root["id"])
    for item in (root, reply):
        call(http, api_base_url, "/comment/like", {"comment_id": item["id"]}, headers[0])

    await_notifications(http, api_base_url, headers[2], 1)
    call(http, api_base_url, "/video/delete", {"id": video_id}, headers[0])
    call(http, api_base_url, "/comment/listThreads", {"video_id": video_id}, status=404)
    call(http, api_base_url, "/comment/listReplies", {"root_id": root["id"]}, status=404)
    for item in (root, reply):
        call(http, api_base_url, "/comment/like", {"comment_id": item["id"]}, headers[0], 404)
    messages = call(http, api_base_url, "/notification/list", {}, headers[2])["messages"]
    assert len(messages) == 1 and messages[0]["comment_id"] == reply["id"]


def test_many_accounts_toggle_reply_likes_concurrently(api_base_url, http, reply_context, create_account, login_account):
    _, headers, videos = reply_context
    video_id = videos[0]["id"]
    root = publish(http, api_base_url, video_id, "多人并发根评论", headers[0])
    reply = publish(http, api_base_url, video_id, "多人并发子评论", headers[1], root["id"])
    users = [login_account(create_account()) for _ in range(12)]
    actors = [{"Authorization": "Bearer " + user["token"]} for user in users]
    body = {"comment_id": reply["id"]}

    start = Barrier(len(actors))

    def first_like(auth):
        start.wait(timeout=10)
        return call(requests, api_base_url, "/comment/like", body, auth)

    with ThreadPoolExecutor(max_workers=12) as pool:
        results = list(pool.map(first_like, actors))
    assert all(result["changed"] and result["is_liked"] for result in results)
    page = call(http, api_base_url, "/comment/listReplies", {"root_id": root["id"]})
    assert page["comments"][0]["likes_count"] == 12

    start = Barrier(len(actors))

    def toggle(auth):
        start.wait(timeout=10)
        for round_number in range(8):
            liked = round_number % 2 == 0
            endpoint = "/comment/like" if liked else "/comment/unlike"
            result = call(requests, api_base_url, endpoint, body, auth)
            assert result["is_liked"] is liked
            assert result["changed"] is (round_number > 0)

    with ThreadPoolExecutor(max_workers=12) as pool:
        list(pool.map(toggle, actors))
    page = call(http, api_base_url, "/comment/listReplies", {"root_id": root["id"]})
    assert (page["comments"][0]["likes_count"], page["comments"][0]["is_liked"]) == (0, False)
